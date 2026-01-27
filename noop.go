//go:build !(aws || openbao)

package main

import (
	"context"
	"iter"
	"log/slog"

	"github.com/stackforger/agent/internal/types"
)

func registerProviderFlags() {}

type NoopActionReceiver struct{}

func (r *NoopActionReceiver) Actions(ctx context.Context) iter.Seq2[types.ReceivedAction, error] {
	return func(yield func(types.ReceivedAction, error) bool) {
		<-ctx.Done()
	}
}

func buildActionReceiver(ctx context.Context, logger *slog.Logger) (types.ActionReceiver, error) {
	return &NoopActionReceiver{}, nil
}

type NoopActionHandler struct{}

func (r *NoopActionHandler) Handle(context.Context, types.Action) error {
	return nil
}

func buildActionHandler(context.Context, *slog.Logger) (*NoopActionHandler, error) {
	return &NoopActionHandler{}, nil
}
