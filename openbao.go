//go:build openbao

package main

import (
	"log/slog"

	"github.com/stackforger/agent/internal/stackproviders/openbao"
	"github.com/stackforger/agent/internal/types"
)

func buildStackProvider(cloudProvider types.CloudProvider, logger *slog.Logger) (types.StackProvider, error) {
	return openbao.NewProvider(cloudProvider, logger)
}
