//go:build local && openbao

package local

import (
	"context"
	"log/slog"

	openbaotypes "github.com/stackforger/agent/internal/stackproviders/openbao/types"
)

// UpgradeClient is a client that handles upgrades.
type UpgradeClient struct {
	logger *slog.Logger
}

// NewUpgradeClient creates a new *UpgradeClient.
func NewUpgradeClient(logger *slog.Logger) *UpgradeClient {
	return &UpgradeClient{logger: logger}
}

// Upgrade upgrades the local node. This is a no-op for the local provider.
func (c *UpgradeClient) Upgrade(context.Context, openbaotypes.UpgradeParams) error {
	c.logger.Info("Not upgrading node for local provider")

	return nil
}
