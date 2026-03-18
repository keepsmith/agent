//go:build local && openbao

package local

import (
	"context"
	"log/slog"

	"github.com/stackforger/agent/internal/cloudproviders/local"
	openbaotypes "github.com/stackforger/agent/internal/stackproviders/openbao/types"
)

// Provider is an OpenBao local cloud provider.
type Provider struct {
	cloudProvider *local.Provider
	logger        *slog.Logger
}

// NewProvider returns a new local OpenBao provider.
func NewProvider(cloudProvider *local.Provider, logger *slog.Logger) (*Provider, error) {
	return &Provider{cloudProvider: cloudProvider, logger: logger}, nil
}

// GetAuthenticator implements [openbaotypes.OpenBaoCloudProvider].
func (p *Provider) GetAuthenticator(httpClient openbaotypes.OpenBaoHTTPClient, cfg openbaotypes.Config) openbaotypes.Authenticator {
	return NewInsecureAuthenticator(
		cfg.ServerAddr,
		httpClient,
	)
}

// GetSnapshotClient implements [openbaotypes.OpenBaoCloudProvider].
func (p *Provider) GetSnapshotClient() openbaotypes.SnapshotClient {
	return NewSnapshotClient("tmp/local/snapshots", p.logger)
}

// GetUpgradeClient implements [openbaotypes.OpenBaoCloudProvider].
func (p *Provider) GetUpgradeClient() openbaotypes.UpgradeClient {
	return NewUpgradeClient(p.logger)
}

// GetAuditLogsUploader implements [openbaotypes.OpenBaoCloudProvider].
func (p *Provider) GetAuditLogsUploader() openbaotypes.AuditLogsUploader {
	return &noopAuditLogsUploader{}
}

type noopAuditLogsUploader struct{}

func (n *noopAuditLogsUploader) UploadRotatedLogs(_ context.Context) error { return nil }
