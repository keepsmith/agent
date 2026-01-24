package agent_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackforger/agent/internal/agent"
)

func TestClient(t *testing.T) {
	t.Run("success resets backoff", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		client := agent.NewClient(server.URL)

		failServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		failClient := agent.NewClient(failServer.URL)
		_ = failClient.SendMetrics(t.Context(), agent.MetricsPayload{})
		failServer.Close()

		require.Greater(t, failClient.GetBackoffDelay(), 0*agent.MinBackoff)

		err := client.SendMetrics(t.Context(), agent.MetricsPayload{})
		require.NoError(t, err)
		assert.Equal(t, 0, int(client.GetBackoffDelay()))
	})

	t.Run("failure increases backoff", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer server.Close()

		client := agent.NewClient(server.URL)

		// First failure
		err := client.SendMetrics(t.Context(), agent.MetricsPayload{})
		require.Error(t, err)
		firstBackoff := client.GetBackoffDelay()

		// Should be around MinBackoff (500ms) +/- 10% jitter
		assert.InDelta(t, agent.MinBackoff, firstBackoff, float64(agent.MinBackoff)*0.15)

		// Second failure - backoff should increase
		err = client.SendMetrics(t.Context(), agent.MetricsPayload{})
		require.Error(t, err)
		secondBackoff := client.GetBackoffDelay()
		assert.Greater(t, secondBackoff, firstBackoff)
	})

	t.Run("backoff caps at max", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer server.Close()

		client := agent.NewClient(server.URL)

		for range 20 {
			_ = client.SendMetrics(t.Context(), agent.MetricsPayload{})
		}

		backoff := client.GetBackoffDelay()
		// Should be around MaxBackoff (30s) +/- 10% jitter
		assert.InDelta(t, agent.MaxBackoff, backoff, float64(agent.MaxBackoff)*0.15)
	})
}
