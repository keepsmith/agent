//go:build openbao

package openbao

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"

	"google.golang.org/grpc"

	"github.com/google/uuid"

	openbaov1 "github.com/stackforger/agent/internal/generated/grpc/openbao/v1"
	openbaotypes "github.com/stackforger/agent/internal/stackproviders/openbao/types"
	"github.com/stackforger/agent/internal/types"
)

// Authenticator authenticates using ambient cloud credentials.
type Authenticator func(ctx context.Context, role string, mount string) (string, error)

// Provider is an OpenBao provider.
type Provider struct {
	cfg           openbaotypes.Config
	httpClient    openbaotypes.OpenBaoHTTPClient
	cloudProvider types.CloudProvider
	actionHandler types.ActionHandler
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

	httpClient := NewOpenBaoHTTPClient(caCertPath)

	openBaoCloudProvider, err := buildOpenBaoCloudProvider(cloudProvider, logger)
	if err != nil {
		return nil, fmt.Errorf("build OpenBao cloud provider: %w", err)
	}

	actionHandler, err := NewActionHandler(
		stackID,
		openBaoCloudProvider.GetAuthenticator(httpClient, cfg),
		openBaoCloudProvider.GetSnapshotClient(),
		NewAPIClient(openbaov1.NewSnapshotsServiceClient(apiConn), logger),
		httpClient,
		cfg,
		logger,
	)
	if err != nil {
		return nil, fmt.Errorf("new action handler: %w", err)
	}

	return &Provider{
		cfg:           cfg,
		httpClient:    httpClient,
		actionHandler: actionHandler,
		cloudProvider: cloudProvider,
	}, nil
}

// GetActionHandler implements [types.StackProvider].
func (p *Provider) GetActionHandler() types.ActionHandler {
	return p.actionHandler
}

// IsReady implements [types.StackProvider].
func (p *Provider) IsReady(ctx context.Context) (bool, error) {
	healthBytes, err := p.getHealthEndpoint(ctx)
	if err != nil {
		return false, fmt.Errorf("get health endpoint: %w", err)
	}

	var healthResp struct {
		Initialized bool `json:"initialized"`
		Sealed      bool `json:"sealed"`
	}
	if err = json.Unmarshal(healthBytes, &healthResp); err != nil {
		return false, fmt.Errorf("unmarshal health response: %w", err)
	}

	return healthResp.Initialized && !healthResp.Sealed, nil
}

// GetMetrics implements [types.StackProvider].
func (p *Provider) GetMetrics(ctx context.Context) (map[string]any, error) {
	healthBytes, err := p.getHealthEndpoint(ctx)
	if err != nil {
		return nil, fmt.Errorf("get health endpoint: %w", err)
	}

	return map[string]any{"health": json.RawMessage(healthBytes)}, nil
}

func (p *Provider) getHealthEndpoint(ctx context.Context) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", p.cfg.ServerAddr+"/v1/sys/health", nil)
	if err != nil {
		return nil, fmt.Errorf("new request: %w", err)
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch sys/health: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	return body, nil
}
