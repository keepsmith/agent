package agent_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/stackforger/agent/internal/agent"
	"github.com/stackforger/agent/internal/generated/mocks"
	"github.com/stackforger/agent/internal/types"
)

func TestAgent(t *testing.T) {
	t.Run("sends metrics on start", func(t *testing.T) {
		var requestCount int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requestCount++
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		collector := mocks.NewMetricsCollector(t)
		collector.EXPECT().
			CollectNodeInfo(mock.Anything).
			Return(agent.NodeInfo{Hostname: "test-host", CloudInstanceID: "i-123"}, nil).
			Once()
		collector.EXPECT().
			CollectMetrics(mock.Anything).
			Return(agent.Metrics{CPUPercent: 50.0}, nil).
			Once()

		actionReceiver := mocks.NewActionReceiver(t)
		actionReceiver.EXPECT().Actions(mock.Anything).Return(noopActionsIterator)
		actionHandler := mocks.NewActionHandler(t)

		cfg := agent.Config{
			ServerURL:    server.URL,
			StackID:      "test-stack",
			SendInterval: time.Hour,
			AgentVersion: "test",
		}

		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()

		a := agent.New(actionReceiver, actionHandler, cfg, slog.New(slog.DiscardHandler), agent.WithCollector(collector))
		require.Equal(t, context.DeadlineExceeded, a.Run(ctx))

		assert.Equal(t, 1, requestCount)
	})

	t.Run("retries with backoff on failure", func(t *testing.T) {
		var requestCount int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requestCount++
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer server.Close()

		collector := &mocks.MetricsCollector{}
		collector.EXPECT().CollectNodeInfo(mock.Anything).Return(agent.NodeInfo{Hostname: "test-host"}, nil).Once()
		collector.EXPECT().CollectMetrics(mock.Anything).Return(agent.Metrics{}, nil)

		actionReceiver := mocks.NewActionReceiver(t)
		actionReceiver.EXPECT().Actions(mock.Anything).Return(noopActionsIterator)
		actionHandler := mocks.NewActionHandler(t)

		cfg := agent.Config{
			ServerURL:    server.URL,
			StackID:      "test-stack",
			SendInterval: 50 * time.Millisecond,
			AgentVersion: "test",
		}

		ctx, cancel := context.WithTimeout(t.Context(), 700*time.Millisecond)
		defer cancel()

		a := agent.New(actionReceiver, actionHandler, cfg, slog.New(slog.DiscardHandler), agent.WithCollector(collector))
		_ = a.Run(ctx)

		assert.GreaterOrEqual(t, requestCount, 2)
		assert.Less(t, requestCount, 10)
	})

	t.Run("shuts down on context cancel", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		collector := mocks.NewMetricsCollector(t)
		collector.EXPECT().
			CollectNodeInfo(mock.Anything).
			Return(agent.NodeInfo{Hostname: "test-host"}, nil).
			Once()
		collector.EXPECT().
			CollectMetrics(mock.Anything).
			Return(agent.Metrics{}, nil).
			Once()

		actionReceiver := mocks.NewActionReceiver(t)
		actionReceiver.EXPECT().Actions(mock.Anything).Return(noopActionsIterator)
		actionHandler := mocks.NewActionHandler(t)

		cfg := agent.Config{
			ServerURL:    server.URL,
			StackID:      "test-stack",
			SendInterval: 1 * time.Hour,
			AgentVersion: "test",
		}

		ctx, cancel := context.WithCancel(t.Context())

		done := make(chan error, 1)
		go func() {
			a := agent.New(actionReceiver, actionHandler, cfg, slog.New(slog.DiscardHandler), agent.WithCollector(collector))
			done <- a.Run(ctx)
		}()

		time.Sleep(50 * time.Millisecond)

		cancel()

		select {
		case err := <-done:
			require.ErrorIs(t, err, context.Canceled)
		case <-time.After(1 * time.Second):
			t.Fatal("agent did not shut down in time")
		}
	})
}

func noopActionsIterator(yield func(types.ReceivedAction, error) bool) {}
