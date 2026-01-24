//go:build openbao

package main

import (
	"log/slog"

	"github.com/stackforger/agent/internal/agent"
)

func buildActionHandler(logger *slog.Logger) (*agent.OpenBaoActionHandler, error) {
	return agent.NewOpenBaoActionHandler(logger), nil
}
