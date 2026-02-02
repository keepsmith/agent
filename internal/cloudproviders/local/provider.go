package local

import (
	"log/slog"

	"github.com/stackforger/agent/internal/types"
)

// Provider is a cloud provider that functions on the local filesystem. It is intended for development and integration
// testing, not production usage.
type Provider struct {
	instanceID     string
	actionEnqueuer types.ActionEnqueuer
	actionConsumer types.ActionConsumer
	logger         *slog.Logger
}

// NewProvider creates a new Provider.
func NewProvider(logger *slog.Logger) (*Provider, error) {
	var actionQueue actionQueue

	return &Provider{
		instanceID:     "i-local",
		actionEnqueuer: NewActionEnqueuer(&actionQueue, logger),
		actionConsumer: NewActionConsumer(&actionQueue, logger),
		logger:         logger,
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

// GetActionConsumer implements [types.CloudProvider].
func (p *Provider) GetActionConsumer() types.ActionConsumer {
	return p.actionConsumer
}

// GetActionEnqueuer implements [types.CloudProvider].
func (p *Provider) GetActionEnqueuer() types.ActionEnqueuer {
	return p.actionEnqueuer
}
