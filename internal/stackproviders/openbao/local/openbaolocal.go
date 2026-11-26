// SPDX-License-Identifier: MPL-2.0

//go:build local && openbao

package local

import (
	"context"
	"log/slog"

	"github.com/keepsmith/agent/internal/cloudproviders/local"
	openbaotypes "github.com/keepsmith/agent/internal/stackproviders/openbao/types"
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
func (p *Provider) GetAuthenticator(httpClient openbaotypes.OpenBaoHTTPClient, apiURL string) openbaotypes.Authenticator {
	return NewInsecureAuthenticator(
		apiURL,
		httpClient,
	)
}

// GetSnapshotClient implements [openbaotypes.OpenBaoCloudProvider].
func (p *Provider) GetSnapshotClient() openbaotypes.SnapshotClient {
	return NewSnapshotClient("tmp/local/snapshots", p.logger)
}

// GetCredentialsManager implements [openbaotypes.OpenBaoCloudProvider].
func (p *Provider) GetCredentialsManager() openbaotypes.CredentialsManager {
	return &noopCredentialsManager{}
}

type noopCredentialsManager struct{}

func (n *noopCredentialsManager) CurrentVersionID(_ context.Context) (string, error) {
	return "", nil
}

func (n *noopCredentialsManager) RestoreVersion(_ context.Context, _ string) error { return nil }
