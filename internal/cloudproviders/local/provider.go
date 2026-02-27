//go:build local

package local

import (
	"log/slog"
)

// Provider is a cloud provider that functions on the local filesystem. It is intended for development and integration
// testing, not production usage.
type Provider struct {
	instanceID string
	logger     *slog.Logger
}

// NewProvider creates a new Provider.
func NewProvider(logger *slog.Logger) (*Provider, error) {
	return &Provider{
		instanceID: "i-local",
		logger:     logger,
	}, nil
}

// Name implements [types.CloudProvider].
func (p *Provider) Name() string {
	return "local"
}

// GetInstanceID implements [types.CloudProvider].
func (p *Provider) GetInstanceID() string {
	return p.instanceID
}

// GetRegion implements [types.CloudProvider].
func (p *Provider) GetRegion() string {
	return "eu-west-1"
}
