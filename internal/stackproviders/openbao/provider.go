//go:build openbao

package openbao

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"time"

	"google.golang.org/grpc"

	"github.com/google/uuid"

	openbaov1 "github.com/stackforger/agent/internal/generated/grpc/openbao/v1"
	sharedv1 "github.com/stackforger/agent/internal/generated/grpc/shared/v1"
	"github.com/stackforger/agent/internal/stackproviders/openbao/httpclient"
	openbaotypes "github.com/stackforger/agent/internal/stackproviders/openbao/types"
	"github.com/stackforger/agent/internal/types"
)

// Authenticator authenticates using ambient cloud credentials.
type Authenticator func(ctx context.Context, role string, mount string) (string, error)

// Provider is an OpenBao provider.
type Provider struct {
	cfg               openbaotypes.Config
	httpClient        openbaotypes.OpenBaoHTTPClient
	apiClient         openbaotypes.APIClient
	upgradeClient     openbaotypes.UpgradeClient
	auditLogsUploader openbaotypes.AuditLogsUploader
	authenticator     openbaotypes.Authenticator
	cloudProvider     types.CloudProvider
	commandHandler    types.CommandHandler
	logger            *slog.Logger
}

// NewProvider builds a new *Provider.
func NewProvider(
	stackID uuid.UUID,
	cloudProvider types.CloudProvider,
	apiConn *grpc.ClientConn,
	logger *slog.Logger,
) (*Provider, error) {
	serverAddr := os.Getenv("BAO_ADDR")
	if serverAddr == "" {
		return nil, fmt.Errorf("missing BAO_ADDR")
	}

	caCertPath := os.Getenv("BAO_CACERT")
	if caCertPath == "" {
		return nil, fmt.Errorf("missing BAO_CACERT")
	}

	cfg := openbaotypes.Config{
		ServerAddr: serverAddr,
		CACertPath: caCertPath,
	}

	httpClient := httpclient.New(caCertPath)

	openBaoCloudProvider, err := buildOpenBaoCloudProvider(cloudProvider, httpClient, cfg, logger)
	if err != nil {
		return nil, fmt.Errorf("build OpenBao cloud provider: %w", err)
	}

	apiClient := struct {
		openbaov1.SnapshotsServiceClient
		openbaov1.UpgradesServiceClient
	}{
		SnapshotsServiceClient: openbaov1.NewSnapshotsServiceClient(apiConn),
		UpgradesServiceClient:  openbaov1.NewUpgradesServiceClient(apiConn),
	}

	authenticator := openBaoCloudProvider.GetAuthenticator(httpClient, cfg)
	commandHandler, err := NewCommandHandler(
		stackID,
		authenticator,
		openBaoCloudProvider.GetSnapshotClient(),
		apiClient,
		httpClient,
		exec.CommandContext,
		cfg,
		logger,
	)
	if err != nil {
		return nil, fmt.Errorf("new command handler: %w", err)
	}

	return &Provider{
		cfg:               cfg,
		httpClient:        httpClient,
		apiClient:         apiClient,
		upgradeClient:     openBaoCloudProvider.GetUpgradeClient(),
		auditLogsUploader: openBaoCloudProvider.GetAuditLogsUploader(),
		authenticator:     authenticator,
		commandHandler:    commandHandler,
		cloudProvider:     cloudProvider,
		logger:            logger,
	}, nil
}

// GetCommandHandler implements [types.StackProvider].
func (p *Provider) GetCommandHandler() types.CommandHandler {
	return p.commandHandler
}

// IsReady implements [types.StackProvider].
//
// TODO: allow additional leeway for server initialization and auth setup to
// complete.
func (p *Provider) IsReady(ctx context.Context) (bool, error) {
	health, err := httpclient.GetHealth(ctx, p.cfg.ServerAddr, p.httpClient)
	if err != nil {
		return false, fmt.Errorf("get health endpoint: %w", err)
	}

	return health.Initialized && !health.Sealed, nil
}

// GetMetrics implements [types.StackProvider].
func (p *Provider) GetMetrics(ctx context.Context) (map[string]any, error) {
	metrics := make(map[string]any)

	if healthBytes, err := httpclient.GetHealthBytes(ctx, p.cfg.ServerAddr, p.httpClient); err != nil {
		// Fail-open, in case the OpenBao server is unavailable.
		p.logger.Info("Failed to fetch OpenBao metrics", "err", err)
		metrics["health_error"] = err.Error()
	} else {
		metrics["health"] = json.RawMessage(healthBytes)
	}

	token, err := p.authenticator.Authenticate(ctx, authenticatorRoleClusterOperator, authenticatorMountClusterOperator)
	if err != nil {
		// Fail-open, in case the OpenBao server is unavailable.
		p.logger.Info("Failed to fetch Raft metrics", "err", err)
		metrics["raft_state_error"] = fmt.Sprintf("authenticator: %s", err.Error())
		return metrics, nil
	}

	if raftStateBytes, err := httpclient.GetRaftStateBytes(ctx, p.cfg.ServerAddr, token, p.httpClient); err != nil {
		// Fail-open, in case the OpenBao server is unavailable.
		p.logger.Info("Failed to fetch OpenBao raft state", "err", err)
		metrics["raft_state_error"] = err.Error()
	} else {
		metrics["raft_state"] = json.RawMessage(raftStateBytes)
	}

	return metrics, nil
}

// Run provides an interface for the agent to run the provider's run loop.
// TODO: panic handling?
func (p *Provider) Run(ctx context.Context) error {
	const upgradeInterval = 10 * time.Second
	const auditLogInterval = time.Hour

	upgradeTicker := time.NewTimer(upgradeInterval)
	defer upgradeTicker.Stop()

	auditLogTicker := time.NewTimer(auditLogInterval)
	defer auditLogTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-upgradeTicker.C:
			upgradeTicker.Stop()

			// checkUpgrade can block for arbitrarily long periods. This is fine for
			// now but must be made async before more dependencies are added to this
			// for/select loop.
			if err := p.checkUpgrade(ctx); err != nil {
				p.logger.Error("Upgrade check failed", "err", err)
				if errors.Is(err, context.Canceled) {
					return err
				}
			}

			upgradeTicker.Reset(upgradeInterval)
		case <-auditLogTicker.C:
			auditLogTicker.Stop()

			if err := p.auditLogsUploader.UploadRotatedLogs(ctx); err != nil {
				p.logger.Error("Audit log upload failed", "err", err)
				if errors.Is(err, context.Canceled) {
					return err
				}
			}

			auditLogTicker.Reset(auditLogInterval)
		}
	}
}

func (p *Provider) checkUpgrade(ctx context.Context) error {
	getStatusResp, err := p.apiClient.GetUpgradeStatus(ctx, &openbaov1.GetUpgradeStatusRequest{
		NodeIdentity: &sharedv1.NodeIdentity{
			CloudProvider:   buildCloudProviderPb(p.cloudProvider.Name()),
			CloudInstanceId: p.cloudProvider.GetInstanceID(),
		},
	})
	if err != nil {
		return fmt.Errorf("get upgrade status: %w", err)
	}

	if getStatusResp.GetStatus() != openbaov1.UpgradeStatus_UPGRADE_STATUS_UPGRADING {
		return nil
	}

	if getStatusResp.GetDownloadSource() != openbaov1.DownloadSource_DOWNLOAD_SOURCE_GITHUB {
		return fmt.Errorf("unknown download source")
	}

	var upgradeErrPtr *string
	upgradeErr := p.upgradeClient.Upgrade(ctx, openbaotypes.UpgradeParams{
		TargetVersion:      getStatusResp.GetTargetVersion(),
		GitHubDownloadPath: getStatusResp.GetDownloadPath(),
		WantLeader:         getStatusResp.GetWantLeader(),
	})
	if upgradeErr != nil {
		upgradeErrPtr = new(upgradeErr.Error())
	}

	_, err = p.apiClient.MarkUpgradeCompleted(ctx, &openbaov1.MarkUpgradeCompletedRequest{
		NodeIdentity: &sharedv1.NodeIdentity{
			CloudProvider:   buildCloudProviderPb(p.cloudProvider.Name()),
			CloudInstanceId: p.cloudProvider.GetInstanceID(),
		},
		Error: upgradeErrPtr,
	})
	if err != nil {
		return fmt.Errorf("mark upgrade completed: %w", err)
	}

	return upgradeErr
}

func buildCloudProviderPb(name string) sharedv1.CloudProvider {
	switch name {
	case "local":
		return sharedv1.CloudProvider_CLOUD_PROVIDER_LOCAL
	case "aws":
		return sharedv1.CloudProvider_CLOUD_PROVIDER_AWS
	default:
		return sharedv1.CloudProvider_CLOUD_PROVIDER_UNSPECIFIED
	}
}
