//go:build local

package local

import (
	"context"
	"log/slog"

	"github.com/stackforger/agent/internal/types"
)

// ActionEnqueuer enqueues actions.
type ActionEnqueuer struct {
	queue  *actionQueue
	logger *slog.Logger
}

// NewActionEnqueuer creates a new ActionEnqueuer.
func NewActionEnqueuer(queue *actionQueue, logger *slog.Logger) *ActionEnqueuer {
	return &ActionEnqueuer{queue: queue, logger: logger}
}

// EnqueueAction enqueues an action in a local in-memory queue.
func (e *ActionEnqueuer) EnqueueAction(_ context.Context, actionType types.ActionType, body []byte) error {
	e.queue.Push(actionType, string(body))

	return nil
}
