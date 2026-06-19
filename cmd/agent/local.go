//go:build local

package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/stackforger/agent/internal/cloudproviders/local"
	"github.com/stackforger/agent/internal/types"
)

func resolveMTLSClientKeyPEM(_ context.Context) (string, error) {
	return os.Getenv("STACKFORGER_API_MTLS_CLIENT_KEY_PEM"), nil
}

func buildCloudProvider(_ context.Context, logger *slog.Logger) (types.CloudProvider, error) {
	return local.NewProvider(logger)
}
