// Package types holds shared types used across the module.
package types //nolint:revive

import (
	"context"
	"iter"
	"net/http"
)

// HTTPClient is an HTTP client.
type HTTPClient interface {
	Do(*http.Request) (*http.Response, error)
}

// Action is an action which the agent is expected to run.
type Action interface {
	ID() string
	Type() string
}

// ReceivedAction is an action that has been received and is pending running.
type ReceivedAction struct {
	Action

	// Done provides an interface for the receiver to commit message processing,
	// and must be called after the consumer has processed the message.
	Done func(ctx context.Context, done bool)
}

// ActionReceiver receives actions for handling.
type ActionReceiver interface {
	Actions(ctx context.Context) iter.Seq2[ReceivedAction, error]
}

// ActionHandler handles actions.
type ActionHandler interface {
	Handle(ctx context.Context, action Action) error
}
