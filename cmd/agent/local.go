// SPDX-License-Identifier: MPL-2.0

//go:build local

package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/keepsmith/agent/internal/cloudproviders/local"
	"github.com/keepsmith/agent/internal/types"
)

func resolveMTLSClientKeyPEM(_ context.Context) (string, error) {
	return os.Getenv("KEEPSMITH_MTLS_CLIENT_KEY_PEM"), nil
}

func buildCloudProvider(_ context.Context, logger *slog.Logger) (types.CloudProvider, error) {
	return local.NewProvider(logger)
}
