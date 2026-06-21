package agent_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/stackforger/agent/internal/agent"
	"github.com/stackforger/agent/internal/buildinfo"
	agentv1 "github.com/stackforger/agent/internal/generated/grpc/agent/v1"
	openbaov1 "github.com/stackforger/agent/internal/generated/grpc/openbao/v1"
	sharedv1 "github.com/stackforger/agent/internal/generated/grpc/shared/v1"
	"github.com/stackforger/agent/internal/generated/mocks"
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

		cmd := &agentv1.Command{
			Id:        "e470c76f-9a7f-4fdc-97cd-77159d034e12",
			CreatedAt: timestamppb.Now(),
			Payload: &agentv1.Command_OpenbaoCreateSnapshot{
				OpenbaoCreateSnapshot: &openbaov1.CreateSnapshotCommand{Scheduled: true},
			},
		}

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
					CloudRegion:  "eu-west-1",
					InstanceType: "t3.medium",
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
		apiClient.
			EXPECT().
			PollCommand(mock.Anything, &agentv1.PollCommandRequest{
				NodeIdentity: &sharedv1.NodeIdentity{
					CloudProvider:   sharedv1.CloudProvider_CLOUD_PROVIDER_AWS,
					CloudInstanceId: "i-123",
				},
			}).
			Return(&agentv1.PollCommandResponse{Command: cmd}, nil)
		apiClient.
			EXPECT().
			CompleteCommand(mock.Anything, &agentv1.CompleteCommandRequest{CommandId: "e470c76f-9a7f-4fdc-97cd-77159d034e12"}).
			Return(&agentv1.CompleteCommandResponse{}, nil)

		commandHandler := mocks.NewCommandHandler(t)
		commandHandler.EXPECT().Handle(mock.Anything, cmd, mock.Anything).Return(nil, nil)

		cloudProvider := mocks.NewCloudProvider(t)
		cloudProvider.EXPECT().Name().Return("aws")
		cloudProvider.EXPECT().GetInstanceID().Return("i-123")
		cloudProvider.EXPECT().GetInstanceType().Return("t3.medium")
		cloudProvider.EXPECT().GetRegion().Return("eu-west-1")

		stackProvider := mocks.NewStackProvider(t)
		stackProvider.EXPECT().GetCommandHandler().Return(commandHandler)
		stackProvider.EXPECT().IsReady(mock.Anything).Return(true, nil)
		stackProvider.EXPECT().Run(mock.Anything).Return(nil)

		cfg := agent.Config{
			StackID:                 uuid.MustParse("7420da0d-5c58-440a-9f02-5d6e383eaea8"),
			SendInterval:            time.Hour,
			CheckStackReadyInterval: 10 * time.Millisecond,
			PollCommandInterval:     20 * time.Millisecond,
			AgentVersion:            "test",
		}

		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()

		a := agent.New(apiClient, cloudProvider, stackProvider, exec.CommandContext, cfg, logger, agent.WithCollector(collector))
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
			RunAndReturn(func(_ context.Context, req *agentv1.PostMetricsRequest, _ ...grpc.CallOption) (*agentv1.PostMetricsResponse, error) {
				requestCount++

				if requestCount < 3 {
					return nil, errors.New("boom")
				}

				assert.Len(t, req.GetMetrics(), 1)

				cancel()
				return &agentv1.PostMetricsResponse{}, nil
			})

		collector := mocks.NewMetricsCollector(t)
		collector.EXPECT().CollectNodeInfo(mock.Anything).Return(agent.NodeInfo{Hostname: "test-host"}, nil).Once()
		collector.EXPECT().CollectMetrics(mock.Anything).Return(agent.Metrics{}, nil)

		commandHandler := mocks.NewCommandHandler(t)

		cloudProvider := mocks.NewCloudProvider(t)
		cloudProvider.EXPECT().Name().Return("aws")
		cloudProvider.EXPECT().GetInstanceID().Return("i-123")
		cloudProvider.EXPECT().GetInstanceType().Return("t3.medium")
		cloudProvider.EXPECT().GetRegion().Return("eu-west-1")

		stackProvider := mocks.NewStackProvider(t)
		stackProvider.EXPECT().GetCommandHandler().Return(commandHandler)
		stackProvider.EXPECT().IsReady(mock.Anything).Return(true, nil)
		stackProvider.EXPECT().Run(mock.Anything).Return(nil)

		cfg := agent.Config{
			StackID:                 uuid.MustParse("66199ac9-5367-45ad-92c2-e676ad9af39a"),
			SendInterval:            50 * time.Millisecond,
			CheckStackReadyInterval: 10 * time.Millisecond,
			AgentVersion:            "test",
		}

		a := agent.New(apiClient, cloudProvider, stackProvider, exec.CommandContext, cfg, logger, agent.WithCollector(collector))
		_ = a.Run(ctx)

		assert.Equal(t, 3, requestCount)
	})

	t.Run("buffers previous metrics on failure", func(t *testing.T) {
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
			RunAndReturn(func(_ context.Context, req *agentv1.PostMetricsRequest, _ ...grpc.CallOption) (*agentv1.PostMetricsResponse, error) {
				requestCount++

				if requestCount < 3 {
					return nil, status.Error(codes.Unavailable, "network down")
				}

				// The number of metrics sent should match the number of retriable
				// errors that have occurred.
				assert.Len(t, req.GetMetrics(), requestCount)

				cancel()
				return &agentv1.PostMetricsResponse{}, nil
			})

		collector := mocks.NewMetricsCollector(t)
		collector.EXPECT().CollectNodeInfo(mock.Anything).Return(agent.NodeInfo{Hostname: "test-host"}, nil).Once()
		collector.EXPECT().CollectMetrics(mock.Anything).Return(agent.Metrics{}, nil)

		commandHandler := mocks.NewCommandHandler(t)

		cloudProvider := mocks.NewCloudProvider(t)
		cloudProvider.EXPECT().Name().Return("aws")
		cloudProvider.EXPECT().GetInstanceID().Return("i-123")
		cloudProvider.EXPECT().GetInstanceType().Return("t3.medium")
		cloudProvider.EXPECT().GetRegion().Return("eu-west-1")

		stackProvider := mocks.NewStackProvider(t)
		stackProvider.EXPECT().GetCommandHandler().Return(commandHandler)
		stackProvider.EXPECT().IsReady(mock.Anything).Return(true, nil)
		stackProvider.EXPECT().Run(mock.Anything).Return(nil)

		cfg := agent.Config{
			StackID:                 uuid.MustParse("66199ac9-5367-45ad-92c2-e676ad9af39a"),
			SendInterval:            50 * time.Millisecond,
			CheckStackReadyInterval: 10 * time.Millisecond,
			AgentVersion:            "test",
		}

		a := agent.New(apiClient, cloudProvider, stackProvider, exec.CommandContext, cfg, logger, agent.WithCollector(collector))
		_ = a.Run(ctx)

		assert.Equal(t, 3, requestCount)
	})

	t.Run("handles a failing command, and sends the error", func(t *testing.T) {
		collector := mocks.NewMetricsCollector(t)
		collector.EXPECT().
			CollectNodeInfo(mock.Anything).
			Return(agent.NodeInfo{Hostname: "test-host"}, nil)
		collector.EXPECT().
			CollectMetrics(mock.Anything).
			Return(agent.Metrics{CPUPercent: 50.0}, nil).
			Once()

		cmd := &agentv1.Command{
			Id:        "e470c76f-9a7f-4fdc-97cd-77159d034e12",
			CreatedAt: timestamppb.Now(),
			Payload: &agentv1.Command_OpenbaoCreateSnapshot{
				OpenbaoCreateSnapshot: &openbaov1.CreateSnapshotCommand{Scheduled: true},
			},
		}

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
					CloudRegion:  "eu-west-1",
					InstanceType: "t3.medium",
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
		apiClient.
			EXPECT().
			PollCommand(mock.Anything, &agentv1.PollCommandRequest{
				NodeIdentity: &sharedv1.NodeIdentity{
					CloudProvider:   sharedv1.CloudProvider_CLOUD_PROVIDER_AWS,
					CloudInstanceId: "i-123",
				},
			}).
			Return(&agentv1.PollCommandResponse{Command: cmd}, nil)
		apiClient.
			EXPECT().
			CompleteCommand(
				mock.Anything,
				&agentv1.CompleteCommandRequest{
					CommandId: "e470c76f-9a7f-4fdc-97cd-77159d034e12",
					Labels:    map[string]string{"foo": "bar"},
					Error:     new("command failed"),
				},
			).
			Return(&agentv1.CompleteCommandResponse{}, nil)

		commandHandler := mocks.NewCommandHandler(t)
		commandHandler.
			EXPECT().
			Handle(mock.Anything, cmd, mock.Anything).
			Return(map[string]string{"foo": "bar"}, errors.New("command failed"))

		cloudProvider := mocks.NewCloudProvider(t)
		cloudProvider.EXPECT().Name().Return("aws")
		cloudProvider.EXPECT().GetInstanceID().Return("i-123")
		cloudProvider.EXPECT().GetInstanceType().Return("t3.medium")
		cloudProvider.EXPECT().GetRegion().Return("eu-west-1")

		stackProvider := mocks.NewStackProvider(t)
		stackProvider.EXPECT().GetCommandHandler().Return(commandHandler)
		stackProvider.EXPECT().IsReady(mock.Anything).Return(true, nil)
		stackProvider.EXPECT().Run(mock.Anything).Return(nil)

		cfg := agent.Config{
			StackID:                 uuid.MustParse("7420da0d-5c58-440a-9f02-5d6e383eaea8"),
			SendInterval:            time.Hour,
			CheckStackReadyInterval: 10 * time.Millisecond,
			PollCommandInterval:     20 * time.Millisecond,
			AgentVersion:            "test",
		}

		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()

		a := agent.New(apiClient, cloudProvider, stackProvider, exec.CommandContext, cfg, logger, agent.WithCollector(collector))
		require.Equal(t, context.DeadlineExceeded, a.Run(ctx))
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

		commandHandler := mocks.NewCommandHandler(t)

		cloudProvider := mocks.NewCloudProvider(t)
		cloudProvider.EXPECT().Name().Return("aws")
		cloudProvider.EXPECT().GetInstanceID().Return("i-123")
		cloudProvider.EXPECT().GetInstanceType().Return("t3.medium")
		cloudProvider.EXPECT().GetRegion().Return("eu-west-1")

		stackProvider := mocks.NewStackProvider(t)
		stackProvider.EXPECT().GetCommandHandler().Return(commandHandler)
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
			a := agent.New(apiClient, cloudProvider, stackProvider, exec.CommandContext, cfg, slog.New(slog.DiscardHandler), agent.WithCollector(collector))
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

func TestAgentUpgrade(t *testing.T) {
	cfg := agent.Config{
		StackID:                 uuid.MustParse("7420da0d-5c58-440a-9f02-5d6e383eaea8"),
		SendInterval:            time.Hour,
		CheckStackReadyInterval: 10 * time.Millisecond,
		PollCommandInterval:     10 * time.Millisecond,
		AgentVersion:            "test",
	}

	const commandID = "9f991ca2-e1a4-4ecb-9011-b2a918ead52c"
	t.Setenv("STACKFORGER_UPGRADE_COMPLETE_COMMAND_ID", commandID)

	cloudProvider := mocks.NewCloudProvider(t)
	cloudProvider.EXPECT().Name().Return("aws")
	cloudProvider.EXPECT().GetInstanceID().Return("i-123")
	cloudProvider.EXPECT().GetInstanceType().Return("t3.medium")
	cloudProvider.EXPECT().GetRegion().Return("eu-west-1")

	stackProvider := mocks.NewStackProvider(t)
	stackProvider.EXPECT().GetCommandHandler().Return(mocks.NewCommandHandler(t))
	stackProvider.EXPECT().IsReady(mock.Anything).Return(true, nil).Maybe()
	stackProvider.EXPECT().Run(mock.Anything).Return(nil)

	collector := mocks.NewMetricsCollector(t)
	collector.EXPECT().CollectNodeInfo(mock.Anything).Return(agent.NodeInfo{Hostname: "test-host"}, nil)
	collector.EXPECT().CollectMetrics(mock.Anything).Return(agent.Metrics{}, nil).Maybe()

	apiClient := mocks.NewAPIClient(t)
	apiClient.EXPECT().RegisterNode(mock.Anything, mock.Anything).Return(&agentv1.RegisterNodeResponse{
		NodeConfig: &agentv1.NodeConfig{
			StackConfig: &agentv1.NodeConfig_Openbao{
				Openbao: &openbaov1.Config{
					SnapshotConfig: &openbaov1.SnapshotConfig{PeriodicIntervalSeconds: 3600},
				},
			},
		},
	}, nil)
	apiClient.EXPECT().PostMetrics(mock.Anything, mock.Anything).Return(&agentv1.PostMetricsResponse{}, nil).Maybe()
	apiClient.EXPECT().PollCommand(mock.Anything, mock.Anything).Return(&agentv1.PollCommandResponse{}, nil).Maybe()
	apiClient.EXPECT().
		CompleteCommand(mock.Anything, &agentv1.CompleteCommandRequest{
			CommandId: commandID,
			Labels:    map[string]string{"agent_version": buildinfo.String()},
		}).
		Return(&agentv1.CompleteCommandResponse{}, nil).
		Once()

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	a := agent.New(apiClient, cloudProvider, stackProvider, exec.CommandContext, cfg, slog.New(slog.DiscardHandler), agent.WithCollector(collector))

	// RegisterNode is called, startup was successful.
	require.Equal(t, context.DeadlineExceeded, a.Run(ctx))
}
