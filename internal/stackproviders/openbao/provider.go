// SPDX-License-Identifier: MPL-2.0

//go:build openbao

package openbao

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"google.golang.org/grpc"

	agentv1 "github.com/keepsmith/agent/internal/generated/grpc/agent/v1"
	openbaov1 "github.com/keepsmith/agent/internal/generated/grpc/openbao/v1"
	sharedv1 "github.com/keepsmith/agent/internal/generated/grpc/shared/v1"
	"github.com/keepsmith/agent/internal/mtlsclient"
	"github.com/keepsmith/agent/internal/stackproviders/openbao/httpclient"
	openbaotypes "github.com/keepsmith/agent/internal/stackproviders/openbao/types"
	"github.com/keepsmith/agent/internal/types"
)

// Authenticator authenticates using ambient cloud credentials.
type Authenticator func(ctx context.Context, role string, mount string) (string, error)

// Provider is an OpenBao provider.
type Provider struct {
	cfg           openbaotypes.Config
	httpClient    openbaotypes.OpenBaoHTTPClient
	apiClient     openbaotypes.APIClient
	authenticator openbaotypes.Authenticator
	cloudProvider types.CloudProvider
	collector     *Collector
	taskHandler   types.TaskHandler
	logger        *slog.Logger
}

// NewProvider builds a new *Provider.
func NewProvider(
	ctx context.Context,
	cfg openbaotypes.Config,
	cloudProvider types.CloudProvider,
	apiConn *grpc.ClientConn,
	mtlsClientCert tls.Certificate,
	logger *slog.Logger,
) (*Provider, error) {
	httpClient, err := newHTTPClient(ctx, cfg, cloudProvider)
	if err != nil {
		return nil, fmt.Errorf("build OpenBao HTTP client: %w", err)
	}

	nodectlHTTPClient, err := mtlsclient.NewHTTPClient(mtlsclient.HTTPClientParams{
		CACertPath:     cfg.NodectlServerCACertPath,
		ServerName:     cfg.NodectlServerName,
		MTLSClientCert: mtlsClientCert,
	})
	if err != nil {
		return nil, fmt.Errorf("build nodectl HTTP client: %w", err)
	}

	apiClient := struct {
		agentv1.MetricsServiceClient
		openbaov1.SnapshotsServiceClient
	}{
		MetricsServiceClient:   agentv1.NewMetricsServiceClient(apiConn),
		SnapshotsServiceClient: openbaov1.NewSnapshotsServiceClient(apiConn),
	}

	openBaoCloudProvider, err := buildOpenBaoCloudProvider(cloudProvider, httpClient, apiClient, cfg, logger)
	if err != nil {
		return nil, fmt.Errorf("build OpenBao cloud provider: %w", err)
	}

	authenticator := openBaoCloudProvider.GetAuthenticator(httpClient, cfg.ClusterURL)
	taskHandler, err := NewTaskHandler(
		cloudProvider,
		openBaoCloudProvider,
		authenticator,
		openBaoCloudProvider.GetSnapshotClient(),
		openBaoCloudProvider.GetCredentialsManager(),
		apiClient,
		httpClient,
		nodectlHTTPClient,
		cfg,
		logger,
	)
	if err != nil {
		return nil, fmt.Errorf("new task handler: %w", err)
	}

	return &Provider{
		cfg:           cfg,
		httpClient:    httpClient,
		apiClient:     apiClient,
		authenticator: authenticator,
		collector:     NewCollector(cloudProvider, httpClient, authenticator, cfg, logger),
		taskHandler:   taskHandler,
		cloudProvider: cloudProvider,
		logger:        logger,
	}, nil
}

func newHTTPClient(ctx context.Context, cfg openbaotypes.Config, cloudProvider types.CloudProvider) (*http.Client, error) {
	if cfg.CACertParameterName == "" {
		return nil, fmt.Errorf("missing OpenBao CA certificate parameter name")
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	cert, err := cloudProvider.GetParameter(ctx, cfg.CACertParameterName)
	if err != nil {
		return nil, fmt.Errorf("get CA certificate parameter: %w", err)
	}

	return httpclient.New([]byte(cert))
}

// GetTaskHandler implements [types.StackProvider].
func (p *Provider) GetTaskHandler() types.TaskHandler {
	return p.taskHandler
}

// IsReady implements [types.StackProvider].
func (p *Provider) IsReady(ctx context.Context) (bool, error) {
	// TODO: this should check cluster-level health
	health, err := httpclient.GetHealth(ctx, p.cfg.ClusterURL, p.httpClient)
	if err != nil {
		return false, fmt.Errorf("get health endpoint: %w", err)
	}

	return health.Initialized && !health.Sealed, nil
}

// Run provides an interface for the agent to run the provider's run loop.
func (p *Provider) Run(ctx context.Context) error {
	metricsTicker := time.NewTicker(p.cfg.CollectMetricsInterval)
	defer metricsTicker.Stop()

	for {
		select {
		case <-metricsTicker.C:
			p.sendMetrics(ctx)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// sendMetrics attempts to collect and send stack metrics to the agent API.
func (p *Provider) sendMetrics(ctx context.Context) {
	metrics, err := p.collector.CollectMetrics(ctx)
	if err != nil {
		p.logger.Error("Error collecting stack metrics", "err", err)
		return
	}

	req, err := buildPostMetricsRequest(p.cloudProvider, metrics)
	if err != nil {
		p.logger.Error("Error building stack metrics", "err", err)
		return
	}

	const timeout = 3 * time.Second
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if _, err = p.apiClient.PostStackMetrics(ctx, req); err != nil {
		p.logger.Error("Error sending stack metrics", "err", err)
		return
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
