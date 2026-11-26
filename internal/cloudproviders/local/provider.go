// SPDX-License-Identifier: MPL-2.0

//go:build local

package local

import (
	"context"
	"errors"
	"log/slog"

	"github.com/keepsmith/agent/internal/types"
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

// GetInstanceType implements [types.CloudProvider].
func (p *Provider) GetInstanceType() string {
	return "N/A"
}

// GetRegion implements [types.CloudProvider].
func (p *Provider) GetRegion() string {
	return "eu-west-1"
}

// GetParameter implements [types.CloudProvider].
func (p *Provider) GetParameter(context.Context, string) (string, error) {
	return "", errors.New("parameter retrieval is not supported by the local provider")
}

// GetNodes implements [types.CloudProvider].
func (p *Provider) GetNodes(context.Context, string) ([]types.Node, error) {
	return nil, nil
}
