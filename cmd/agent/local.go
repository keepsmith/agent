//go:build local

package main

import (
	"context"
	"log/slog"

	"github.com/stackforger/agent/internal/cloudproviders/local"
	"github.com/stackforger/agent/internal/types"
)

func buildCloudProvider(_ context.Context, logger *slog.Logger) (types.CloudProvider, error) {
	return local.NewProvider(logger)
}
