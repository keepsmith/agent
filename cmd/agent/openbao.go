//go:build openbao

package main

import (
	"log/slog"

	"google.golang.org/grpc"

	"github.com/stackforger/agent/internal/stackproviders/openbao"
	"github.com/stackforger/agent/internal/types"
)

func buildStackProvider(
	cloudProvider types.CloudProvider,
	apiConn *grpc.ClientConn,
	logger *slog.Logger,
) (types.StackProvider, error) {
	return openbao.NewProvider(cloudProvider, apiConn, logger)
}
