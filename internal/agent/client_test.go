package agent_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/stackforger/agent/internal/agent"
	agentv1 "github.com/stackforger/agent/internal/generated/grpc/agent/v1"
	"github.com/stackforger/agent/internal/generated/mocks"
)

func TestClient(t *testing.T) {
	payload := agent.MetricsPayload{Node: agent.NodeInfo{CloudProvider: "aws"}}

	t.Run("success resets backoff", func(t *testing.T) {
		apiClient := mocks.NewAPIClient(t)
		apiClient.
			EXPECT().
			PostMetrics(mock.Anything, mock.Anything).
			Once().
			Return(nil, errors.New("boom"))

		client := agent.NewClient(apiClient)
		require.Error(t, client.SendMetrics(t.Context(), payload))
		require.Greater(t, client.GetBackoffDelay(), 0*agent.MinBackoff)

		apiClient.
			EXPECT().
			PostMetrics(mock.Anything, mock.Anything).
			Once().
			Return(&agentv1.PostMetricsResponse{}, nil)

		require.NoError(t, client.SendMetrics(t.Context(), payload))
		assert.Equal(t, 0, int(client.GetBackoffDelay()))
	})

	t.Run("failure increases backoff", func(t *testing.T) {
		apiClient := mocks.NewAPIClient(t)
		apiClient.
			EXPECT().
			PostMetrics(mock.Anything, mock.Anything).
			Return(nil, errors.New("boom"))

		client := agent.NewClient(apiClient)

		// First failure
		require.Error(t, client.SendMetrics(t.Context(), payload))
		firstBackoff := client.GetBackoffDelay()

		// Should be around MinBackoff (500ms) +/- 10% jitter
		assert.InDelta(t, agent.MinBackoff, firstBackoff, float64(agent.MinBackoff)*0.15)

		// Second failure - backoff should increase
		require.Error(t, client.SendMetrics(t.Context(), payload))
		secondBackoff := client.GetBackoffDelay()
		assert.Greater(t, secondBackoff, firstBackoff)
	})

	t.Run("backoff caps at max", func(t *testing.T) {
		apiClient := mocks.NewAPIClient(t)
		apiClient.
			EXPECT().
			PostMetrics(mock.Anything, mock.Anything).
			Return(nil, errors.New("boom"))

		client := agent.NewClient(apiClient)

		for range 20 {
			require.Error(t, client.SendMetrics(t.Context(), payload))
		}

		backoff := client.GetBackoffDelay()
		// Should be around MaxBackoff (30s) +/- 10% jitter
		assert.InDelta(t, agent.MaxBackoff, backoff, float64(agent.MaxBackoff)*0.15)
	})
}
