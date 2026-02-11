//go:build local

package local

import (
	"context"
	"iter"
	"log/slog"
	"time"

	"github.com/stackforger/agent/internal/types"
)

// ActionConsumer consumes actions.
type ActionConsumer struct {
	queue  *actionQueue
	logger *slog.Logger
}

type action struct {
	id         string
	actionType types.ActionType
	body       string
}

// ID returns a unique ID for this action invocation.
func (a action) ID() string {
	return a.id
}

// Type returns the type of this action, which is typically stack-specific.
func (a action) Type() types.ActionType {
	return a.actionType
}

// Body returns the body of the message.
func (a action) Body() string {
	return a.body
}

// NewActionConsumer creates a new action consumer.
func NewActionConsumer(queue *actionQueue, logger *slog.Logger) *ActionConsumer {
	return &ActionConsumer{queue: queue, logger: logger}
}

// Actions returns an iterator which returns consumed actions, and any error experienced consuming them.
func (r *ActionConsumer) Actions(context.Context) iter.Seq2[types.ConsumedAction, error] {
	return func(yield func(types.ConsumedAction, error) bool) {
		for {
			act, ok := r.queue.Pop()
			if !ok {
				time.Sleep(time.Second)
				continue
			}

			consumedAction := types.ConsumedAction{
				Action: act,
				Done:   func(context.Context, bool) {},
			}

			if !yield(consumedAction, nil) {
				return
			}
		}
	}
}
