package agent_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/stackforger/agent/internal/agent"
	agentv1 "github.com/stackforger/agent/internal/generated/grpc/agent/v1"
	openbaov1 "github.com/stackforger/agent/internal/generated/grpc/openbao/v1"
	sharedv1 "github.com/stackforger/agent/internal/generated/grpc/shared/v1"
	"github.com/stackforger/agent/internal/generated/mocks"
	"github.com/stackforger/agent/internal/types"
)

func TestAgent(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug}))

	t.Run("registers node and sends metrics on start", func(t *testing.T) {
		collector := mocks.NewMetricsCollector(t)
		collector.EXPECT().
			CollectNodeInfo(mock.Anything).
			Return(agent.NodeInfo{Hostname: "test-host"}, nil)
		collector.EXPECT().
			CollectMetrics(mock.Anything).
			Return(agent.Metrics{CPUPercent: 50.0}, nil).
			Once()

		apiClient := mocks.NewAPIClient(t)
		apiClient.
			EXPECT().
			RegisterNode(mock.Anything, &agentv1.RegisterNodeRequest{
				Node: &agentv1.Node{
					Hostname: "test-host",
					NodeIdentity: &sharedv1.NodeIdentity{
						CloudProvider:   sharedv1.CloudProvider_CLOUD_PROVIDER_AWS,
						CloudInstanceId: "i-123",
					},
					CloudRegion: "eu-west-1",
				},
			}).
			Once().
			Return(&agentv1.RegisterNodeResponse{
				NodeConfig: &agentv1.NodeConfig{
					StackConfig: &agentv1.NodeConfig_Openbao{
						Openbao: &openbaov1.Config{
							SnapshotConfig: &openbaov1.SnapshotConfig{
								PeriodicIntervalSeconds: 3600,
							},
						},
					},
				},
			}, nil)
		apiClient.
			EXPECT().
			PostMetrics(mock.Anything, mock.Anything).
			Once().
			Return(&agentv1.PostMetricsResponse{}, nil)

		actionConsumer := mocks.NewActionConsumer(t)
		actionConsumer.EXPECT().Actions(mock.Anything).Return(noopActionsIterator)
		actionHandler := mocks.NewActionHandler(t)
		actionEnqueuer := mocks.NewActionEnqueuer(t)

		cloudProvider := mocks.NewCloudProvider(t)
		cloudProvider.EXPECT().Name().Return("aws")
		cloudProvider.EXPECT().GetInstanceID().Return("i-123")
		cloudProvider.EXPECT().GetRegion().Return("eu-west-1")
		cloudProvider.EXPECT().GetActionConsumer().Return(actionConsumer)
		cloudProvider.EXPECT().GetActionEnqueuer().Return(actionEnqueuer)

		stackProvider := mocks.NewStackProvider(t)
		stackProvider.EXPECT().GetActionHandler().Return(actionHandler)
		stackProvider.EXPECT().IsReady(mock.Anything).Return(true, nil)
		stackProvider.EXPECT().Run(mock.Anything).Return(nil)

		cfg := agent.Config{
			StackID:                 uuid.MustParse("7420da0d-5c58-440a-9f02-5d6e383eaea8"),
			SendInterval:            time.Hour,
			CheckStackReadyInterval: 10 * time.Millisecond,
			AgentVersion:            "test",
		}

		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()

		a := agent.New(apiClient, cloudProvider, stackProvider, cfg, logger, agent.WithCollector(collector))
		require.Equal(t, context.DeadlineExceeded, a.Run(ctx))
	})

	t.Run("retries with backoff on failure", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		var requestCount int
		apiClient := mocks.NewAPIClient(t)
		apiClient.
			EXPECT().
			RegisterNode(mock.Anything, mock.Anything).
			Once().
			Return(&agentv1.RegisterNodeResponse{
				NodeConfig: &agentv1.NodeConfig{
					StackConfig: &agentv1.NodeConfig_Openbao{
						Openbao: &openbaov1.Config{
							SnapshotConfig: &openbaov1.SnapshotConfig{PeriodicIntervalSeconds: 3600},
						},
					},
				},
			}, nil)
		apiClient.
			EXPECT().
			PostMetrics(mock.Anything, mock.Anything).
			RunAndReturn(func(context.Context, *agentv1.PostMetricsRequest, ...grpc.CallOption) (*agentv1.PostMetricsResponse, error) {
				requestCount++

				if requestCount < 3 {
					return nil, errors.New("boom")
				}

				cancel()
				return &agentv1.PostMetricsResponse{}, nil
			})

		collector := mocks.NewMetricsCollector(t)
		collector.EXPECT().CollectNodeInfo(mock.Anything).Return(agent.NodeInfo{Hostname: "test-host"}, nil).Once()
		collector.EXPECT().CollectMetrics(mock.Anything).Return(agent.Metrics{}, nil)

		actionConsumer := mocks.NewActionConsumer(t)
		actionConsumer.EXPECT().Actions(mock.Anything).Return(noopActionsIterator)
		actionHandler := mocks.NewActionHandler(t)
		actionEnqueuer := mocks.NewActionEnqueuer(t)

		cloudProvider := mocks.NewCloudProvider(t)
		cloudProvider.EXPECT().Name().Return("aws")
		cloudProvider.EXPECT().GetInstanceID().Return("i-123")
		cloudProvider.EXPECT().GetRegion().Return("eu-west-1")
		cloudProvider.EXPECT().GetActionConsumer().Return(actionConsumer)
		cloudProvider.EXPECT().GetActionEnqueuer().Return(actionEnqueuer)

		stackProvider := mocks.NewStackProvider(t)
		stackProvider.EXPECT().GetActionHandler().Return(actionHandler)
		stackProvider.EXPECT().IsReady(mock.Anything).Return(true, nil)
		stackProvider.EXPECT().Run(mock.Anything).Return(nil)

		cfg := agent.Config{
			StackID:                 uuid.MustParse("66199ac9-5367-45ad-92c2-e676ad9af39a"),
			SendInterval:            50 * time.Millisecond,
			CheckStackReadyInterval: 10 * time.Millisecond,
			AgentVersion:            "test",
		}

		a := agent.New(apiClient, cloudProvider, stackProvider, cfg, logger, agent.WithCollector(collector))
		_ = a.Run(ctx)

		assert.Equal(t, 3, requestCount)
	})

	t.Run("shuts down on context cancel", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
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

		apiClient := mocks.NewAPIClient(t)
		apiClient.
			EXPECT().
			RegisterNode(mock.Anything, mock.Anything).
			Once().
			Return(&agentv1.RegisterNodeResponse{
				NodeConfig: &agentv1.NodeConfig{
					StackConfig: &agentv1.NodeConfig_Openbao{
						Openbao: &openbaov1.Config{
							SnapshotConfig: &openbaov1.SnapshotConfig{PeriodicIntervalSeconds: 3600},
						},
					},
				},
			}, nil)
		apiClient.EXPECT().
			PostMetrics(mock.Anything, mock.Anything).
			Return(&agentv1.PostMetricsResponse{}, nil)

		actionConsumer := mocks.NewActionConsumer(t)
		actionConsumer.EXPECT().Actions(mock.Anything).Return(noopActionsIterator)
		actionHandler := mocks.NewActionHandler(t)
		actionEnqueuer := mocks.NewActionEnqueuer(t)

		cloudProvider := mocks.NewCloudProvider(t)
		cloudProvider.EXPECT().Name().Return("aws")
		cloudProvider.EXPECT().GetInstanceID().Return("i-123")
		cloudProvider.EXPECT().GetRegion().Return("eu-west-1")
		cloudProvider.EXPECT().GetActionConsumer().Return(actionConsumer)
		cloudProvider.EXPECT().GetActionEnqueuer().Return(actionEnqueuer)

		stackProvider := mocks.NewStackProvider(t)
		stackProvider.EXPECT().GetActionHandler().Return(actionHandler)
		stackProvider.EXPECT().IsReady(mock.Anything).Return(true, nil)
		stackProvider.EXPECT().Run(mock.Anything).Return(nil)

		cfg := agent.Config{
			StackID:                 uuid.MustParse("a24e4c21-987a-48b3-b385-87b2b8f953d7"),
			SendInterval:            time.Hour,
			CheckStackReadyInterval: 10 * time.Millisecond,
			AgentVersion:            "test",
		}

		ctx, cancel := context.WithCancel(t.Context())

		done := make(chan error, 1)
		go func() {
			a := agent.New(apiClient, cloudProvider, stackProvider, cfg, slog.New(slog.DiscardHandler), agent.WithCollector(collector))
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

func noopActionsIterator(func(types.ConsumedAction, error) bool) {}
