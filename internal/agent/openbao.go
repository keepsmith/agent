//go:build openbao

package agent

import (
	"context"
	"log/slog"

	"github.com/stackforger/agent/internal/types"
)

type OpenBaoActionHandler struct {
	logger *slog.Logger
}

func NewOpenBaoActionHandler(logger *slog.Logger) *OpenBaoActionHandler {
	return &OpenBaoActionHandler{logger: logger}
}

func (h *OpenBaoActionHandler) Handle(ctx context.Context, action types.Action) error {
	h.logger.Info("OpenBao action handler: handle action", "action", action.ID(), "type", action.Type())
	return nil
}
