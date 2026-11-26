// SPDX-License-Identifier: MPL-2.0

package agent_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/keepsmith/agent/internal/agent"
	agentv1 "github.com/keepsmith/agent/internal/generated/grpc/agent/v1"
	openbaov1 "github.com/keepsmith/agent/internal/generated/grpc/openbao/v1"
	sharedv1 "github.com/keepsmith/agent/internal/generated/grpc/shared/v1"
	"github.com/keepsmith/agent/internal/generated/mocks"
	"github.com/keepsmith/agent/internal/types"
)

var agentNode = types.Node{
	CloudInstanceID: "i-123",
	CloudProvider:   "aws",
	CloudRegion:     "eu-west-1",
	Hostname:        "test-host",
	InstanceType:    "t3.medium",
	PrivateIPV4:     "10.0.0.1",
	Role:            types.NodeRoleAgent,
}

func agentNodeIdentity() *sharedv1.NodeIdentity {
	return &sharedv1.NodeIdentity{
		CloudProvider:   sharedv1.CloudProvider_CLOUD_PROVIDER_AWS,
		CloudInstanceId: "i-123",
	}
}

func registerNodeRequest() *agentv1.RegisterNodeRequest {
	return &agentv1.RegisterNodeRequest{
		Node: &agentv1.Node{
			NodeIdentity: agentNodeIdentity(),
			Role:         agentv1.NodeRole_NODE_ROLE_AGENT,
			Hostname:     "test-host",
			PrivateIpv4:  "10.0.0.1",
			CloudRegion:  "eu-west-1",
			InstanceType: "t3.medium",
		},
	}
}

func registerNodeResponse() *agentv1.RegisterNodeResponse {
	return &agentv1.RegisterNodeResponse{
		StackConfig: &agentv1.StackConfig{
			Config: &agentv1.StackConfig_Openbao{
				Openbao: &openbaov1.Config{
					SnapshotConfig: &openbaov1.SnapshotConfig{PeriodicIntervalSeconds: 3600},
				},
			},
		},
	}
}

func TestAgent(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug}))

	t.Run("registers node and sends metrics on start", func(t *testing.T) {
		collector := mocks.NewMetricsCollector(t)
		collector.EXPECT().
			CollectMetrics(mock.Anything).
			Return([]agent.Metrics{{Node: agentNode, CPUPercent: 50.0}}, nil).
			Once()

		task := &agentv1.Task{
			Id:        "e470c76f-9a7f-4fdc-97cd-77159d034e12",
			CreatedAt: timestamppb.Now(),
			Payload: &agentv1.Task_OpenbaoCreateSnapshot{
				OpenbaoCreateSnapshot: &openbaov1.CreateSnapshotTask{Scheduled: true},
			},
		}

		apiClient := mocks.NewAPIClient(t)
		apiClient.
			EXPECT().
			RegisterNode(mock.Anything, registerNodeRequest()).
			Once().
			Return(registerNodeResponse(), nil)
		apiClient.
			EXPECT().
			PostNodeMetrics(mock.Anything, mock.Anything).
			Once().
			Return(&agentv1.PostNodeMetricsResponse{}, nil)
		apiClient.
			EXPECT().
			PollTask(mock.Anything, &agentv1.PollTaskRequest{AgentIdentity: agentNodeIdentity()}).
			Return(&agentv1.PollTaskResponse{Task: task}, nil)
		apiClient.
			EXPECT().
			CompleteTask(mock.Anything, &agentv1.CompleteTaskRequest{TaskId: "e470c76f-9a7f-4fdc-97cd-77159d034e12"}).
			Return(&agentv1.CompleteTaskResponse{}, nil)

		taskHandler := mocks.NewTaskHandler(t)
		taskHandler.
			EXPECT().
			Handle(mock.Anything, task, mock.MatchedBy(func(stackCfg *agentv1.StackConfig) bool {
				return stackCfg.GetOpenbao().GetSnapshotConfig().GetPeriodicIntervalSeconds() == 3600
			})).
			Return(nil, nil)

		cloudProvider := mocks.NewCloudProvider(t)
		cloudProvider.EXPECT().Name().Return("aws")
		cloudProvider.EXPECT().GetInstanceID().Return("i-123")

		stackProvider := mocks.NewStackProvider(t)
		stackProvider.EXPECT().GetTaskHandler().Return(taskHandler)
		stackProvider.EXPECT().IsReady(mock.Anything).Return(true, nil)
		stackProvider.EXPECT().Run(mock.Anything).Return(nil)

		cfg := agent.Config{
			SendInterval:            time.Hour,
			CheckStackReadyInterval: 10 * time.Millisecond,
			PollTaskInterval:        20 * time.Millisecond,
			AgentVersion:            "test",
		}

		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()

		a := agent.New(apiClient, agent.NodeExporterHTTPClients{}, cloudProvider, stackProvider, cfg, logger, agent.WithCollector(collector))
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
			Return(registerNodeResponse(), nil)
		apiClient.
			EXPECT().
			PostNodeMetrics(mock.Anything, mock.Anything).
			RunAndReturn(func(_ context.Context, req *agentv1.PostNodeMetricsRequest, _ ...grpc.CallOption) (*agentv1.PostNodeMetricsResponse, error) {
				requestCount++

				if requestCount < 3 {
					return nil, errors.New("boom")
				}

				assert.Len(t, req.GetNodeMetrics(), 1)

				cancel()
				return &agentv1.PostNodeMetricsResponse{}, nil
			})

		collector := mocks.NewMetricsCollector(t)
		collector.EXPECT().CollectMetrics(mock.Anything).Return([]agent.Metrics{{Node: agentNode}}, nil)

		taskHandler := mocks.NewTaskHandler(t)

		cloudProvider := mocks.NewCloudProvider(t)
		cloudProvider.EXPECT().Name().Return("aws")
		cloudProvider.EXPECT().GetInstanceID().Return("i-123")

		stackProvider := mocks.NewStackProvider(t)
		stackProvider.EXPECT().GetTaskHandler().Return(taskHandler)
		stackProvider.EXPECT().IsReady(mock.Anything).Return(true, nil)
		stackProvider.EXPECT().Run(mock.Anything).Return(nil)

		cfg := agent.Config{
			SendInterval:            50 * time.Millisecond,
			CheckStackReadyInterval: 10 * time.Millisecond,
			AgentVersion:            "test",
		}

		a := agent.New(apiClient, agent.NodeExporterHTTPClients{}, cloudProvider, stackProvider, cfg, logger, agent.WithCollector(collector))
		_ = a.Run(ctx)

		assert.Equal(t, 3, requestCount)
	})

	t.Run("does not buffer metrics across retriable failures", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		var requestCount int
		apiClient := mocks.NewAPIClient(t)
		apiClient.
			EXPECT().
			RegisterNode(mock.Anything, mock.Anything).
			Once().
			Return(registerNodeResponse(), nil)
		apiClient.
			EXPECT().
			PostNodeMetrics(mock.Anything, mock.Anything).
			RunAndReturn(func(_ context.Context, req *agentv1.PostNodeMetricsRequest, _ ...grpc.CallOption) (*agentv1.PostNodeMetricsResponse, error) {
				requestCount++

				assert.Len(t, req.GetNodeMetrics(), 1)
				assert.Equal(t, "i-123", req.GetNodeMetrics()[0].GetNodeIdentity().GetCloudInstanceId())

				if requestCount < 3 {
					return nil, status.Error(codes.Unavailable, "network down")
				}

				cancel()
				return &agentv1.PostNodeMetricsResponse{}, nil
			})

		collector := mocks.NewMetricsCollector(t)
		collector.EXPECT().CollectMetrics(mock.Anything).Return([]agent.Metrics{{Node: agentNode}}, nil)

		taskHandler := mocks.NewTaskHandler(t)

		cloudProvider := mocks.NewCloudProvider(t)
		cloudProvider.EXPECT().Name().Return("aws")
		cloudProvider.EXPECT().GetInstanceID().Return("i-123")

		stackProvider := mocks.NewStackProvider(t)
		stackProvider.EXPECT().GetTaskHandler().Return(taskHandler)
		stackProvider.EXPECT().IsReady(mock.Anything).Return(true, nil)
		stackProvider.EXPECT().Run(mock.Anything).Return(nil)

		cfg := agent.Config{
			SendInterval:            50 * time.Millisecond,
			CheckStackReadyInterval: 10 * time.Millisecond,
			AgentVersion:            "test",
		}

		a := agent.New(apiClient, agent.NodeExporterHTTPClients{}, cloudProvider, stackProvider, cfg, logger, agent.WithCollector(collector))
		_ = a.Run(ctx)

		assert.Equal(t, 3, requestCount)
	})

	t.Run("handles a failing task, and sends the error", func(t *testing.T) {
		collector := mocks.NewMetricsCollector(t)
		collector.EXPECT().
			CollectMetrics(mock.Anything).
			Return([]agent.Metrics{{Node: agentNode, CPUPercent: 50.0}}, nil).
			Once()

		task := &agentv1.Task{
			Id:        "e470c76f-9a7f-4fdc-97cd-77159d034e12",
			CreatedAt: timestamppb.Now(),
			Payload: &agentv1.Task_OpenbaoCreateSnapshot{
				OpenbaoCreateSnapshot: &openbaov1.CreateSnapshotTask{Scheduled: true},
			},
		}

		apiClient := mocks.NewAPIClient(t)
		apiClient.
			EXPECT().
			RegisterNode(mock.Anything, registerNodeRequest()).
			Once().
			Return(registerNodeResponse(), nil)
		apiClient.
			EXPECT().
			PostNodeMetrics(mock.Anything, mock.Anything).
			Once().
			Return(&agentv1.PostNodeMetricsResponse{}, nil)
		apiClient.
			EXPECT().
			PollTask(mock.Anything, &agentv1.PollTaskRequest{AgentIdentity: agentNodeIdentity()}).
			Return(&agentv1.PollTaskResponse{Task: task}, nil)
		apiClient.
			EXPECT().
			CompleteTask(
				mock.Anything,
				&agentv1.CompleteTaskRequest{
					TaskId: "e470c76f-9a7f-4fdc-97cd-77159d034e12",
					Labels: map[string]string{"foo": "bar"},
					Error:  new("task failed"),
				},
			).
			Return(&agentv1.CompleteTaskResponse{}, nil)

		taskHandler := mocks.NewTaskHandler(t)
		taskHandler.
			EXPECT().
			Handle(mock.Anything, task, mock.Anything).
			Return(map[string]string{"foo": "bar"}, errors.New("task failed"))

		cloudProvider := mocks.NewCloudProvider(t)
		cloudProvider.EXPECT().Name().Return("aws")
		cloudProvider.EXPECT().GetInstanceID().Return("i-123")

		stackProvider := mocks.NewStackProvider(t)
		stackProvider.EXPECT().GetTaskHandler().Return(taskHandler)
		stackProvider.EXPECT().IsReady(mock.Anything).Return(true, nil)
		stackProvider.EXPECT().Run(mock.Anything).Return(nil)

		cfg := agent.Config{
			SendInterval:            time.Hour,
			CheckStackReadyInterval: 10 * time.Millisecond,
			PollTaskInterval:        20 * time.Millisecond,
			AgentVersion:            "test",
		}

		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()

		a := agent.New(apiClient, agent.NodeExporterHTTPClients{}, cloudProvider, stackProvider, cfg, logger, agent.WithCollector(collector))
		require.Equal(t, context.DeadlineExceeded, a.Run(ctx))
	})

	t.Run("shuts down on context cancel", func(t *testing.T) {
		collector := mocks.NewMetricsCollector(t)
		collector.EXPECT().
			CollectMetrics(mock.Anything).
			Return([]agent.Metrics{{Node: agentNode}}, nil).
			Once()

		apiClient := mocks.NewAPIClient(t)
		apiClient.
			EXPECT().
			RegisterNode(mock.Anything, mock.Anything).
			Once().
			Return(registerNodeResponse(), nil)
		apiClient.EXPECT().
			PostNodeMetrics(mock.Anything, mock.Anything).
			Return(&agentv1.PostNodeMetricsResponse{}, nil)

		taskHandler := mocks.NewTaskHandler(t)

		cloudProvider := mocks.NewCloudProvider(t)
		cloudProvider.EXPECT().Name().Return("aws")
		cloudProvider.EXPECT().GetInstanceID().Return("i-123")

		stackProvider := mocks.NewStackProvider(t)
		stackProvider.EXPECT().GetTaskHandler().Return(taskHandler)
		stackProvider.EXPECT().IsReady(mock.Anything).Return(true, nil)
		stackProvider.EXPECT().Run(mock.Anything).Return(nil)

		cfg := agent.Config{
			SendInterval:            time.Hour,
			CheckStackReadyInterval: 10 * time.Millisecond,
			AgentVersion:            "test",
		}

		ctx, cancel := context.WithCancel(t.Context())

		done := make(chan error, 1)
		go func() {
			a := agent.New(apiClient, agent.NodeExporterHTTPClients{}, cloudProvider, stackProvider, cfg, slog.New(slog.DiscardHandler), agent.WithCollector(collector))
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
