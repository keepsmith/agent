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

	apiClient := struct {
		openbaov1.SnapshotsServiceClient
		openbaov1.UpgradesServiceClient
		openbaov1.AuditLogsServiceClient
	}{
		SnapshotsServiceClient: openbaov1.NewSnapshotsServiceClient(apiConn),
		UpgradesServiceClient:  openbaov1.NewUpgradesServiceClient(apiConn),
		AuditLogsServiceClient: openbaov1.NewAuditLogsServiceClient(apiConn),
	}

	openBaoCloudProvider, err := buildOpenBaoCloudProvider(cloudProvider, httpClient, apiClient, cfg, logger)
	if err != nil {
		return nil, fmt.Errorf("build OpenBao cloud provider: %w", err)
	}

	authenticator := openBaoCloudProvider.GetAuthenticator(httpClient, cfg)
	commandHandler, err := NewCommandHandler(
		stackID,
		cloudProvider,
		authenticator,
		openBaoCloudProvider.GetSnapshotClient(),
		openBaoCloudProvider.GetUpgradeClient(),
		openBaoCloudProvider.GetAuditLogsUploader(),
		openBaoCloudProvider.GetCredentialsManager(),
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

	token, err := p.authenticator.Authenticate(ctx, openbaotypes.AuthenticatorRoleClusterOperator, openbaotypes.AuthenticatorMountClusterOperator)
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
		if errors.Is(err, httpclient.ErrTokenRejected) {
			p.authenticator.Invalidate(openbaotypes.AuthenticatorRoleClusterOperator, openbaotypes.AuthenticatorMountClusterOperator)
		}
	} else {
		metrics["raft_state"] = json.RawMessage(raftStateBytes)
	}

	return metrics, nil
}

// Run provides an interface for the agent to run the provider's run loop.
// TODO: panic handling?
func (p *Provider) Run(ctx context.Context) error {
	const auditLogInterval = time.Hour

	defer p.flushAuditLogs(ctx)

	auditLogTicker := time.NewTimer(auditLogInterval)
	defer auditLogTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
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

// flushAuditLogs forces a final audit log rotation and upload before shutdown,
// capturing the active log segment that has not yet been rotated. It runs on a
// detached, time-bounded context so it can complete after the run loop's
// context has been cancelled, within the systemd stop timeout.
func (p *Provider) flushAuditLogs(ctx context.Context) {
	const timeout = 90 * time.Second

	flushCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()

	p.logger.Info("Flushing audit logs before shutdown")

	if err := p.auditLogsUploader.ForceRotate(flushCtx); err != nil {
		p.logger.Error("Failed to force audit log rotation on shutdown", "err", err)
	}

	if err := p.auditLogsUploader.UploadRotatedLogs(flushCtx); err != nil {
		p.logger.Error("Final audit log upload failed", "err", err)
	}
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
