package agent_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/testing/protocmp"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/stackforger/agent/internal/agent"
	agentv1 "github.com/stackforger/agent/internal/generated/grpc/agent/v1"
	openbaov1 "github.com/stackforger/agent/internal/generated/grpc/openbao/v1"
	"github.com/stackforger/agent/internal/generated/mocks"
	"github.com/stackforger/agent/internal/types"
)

func TestClientPostMetrics(t *testing.T) {
	ts := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	testCases := []struct {
		name    string
		payload agent.MetricsPayload
		wantReq *agentv1.PostMetricsRequest
		wantErr string
	}{
		{
			name: "success",
			payload: agent.MetricsPayload{
				StackID:      "47b4a6bb-0897-4fe9-9b4b-982ecb40ff1d",
				AgentVersion: "1.0.0",
				Metrics: []agent.Metrics{
					{
						Timestamp:        ts,
						CPUPercent:       20.1,
						MemoryUsedBytes:  100000,
						MemoryTotalBytes: 200000,
						DiskUsage: []agent.DiskUsage{
							{
								Path:  "/mnt",
								Total: 1000000,
								Used:  2000000,
							},
						},
						LoadAverage1m:    1.0,
						LoadAverage5m:    0.9,
						LoadAverage15m:   0.8,
						NetworkBytesSent: 1024,
						NetworkBytesRecv: 2048,
					},
				},
			},
			wantReq: &agentv1.PostMetricsRequest{
				StackId:      "47b4a6bb-0897-4fe9-9b4b-982ecb40ff1d",
				AgentVersion: "1.0.0",
				NodeIdentity: &agentv1.NodeIdentity{
					CloudProvider:   agentv1.CloudProvider_CLOUD_PROVIDER_AWS,
					CloudInstanceId: "i-1234567890",
				},
				Metrics: []*agentv1.Metrics{
					{
						CpuPercent:       20.1,
						MemoryUsedBytes:  100000,
						MemoryTotalBytes: 200000,
						DiskUsages: []*agentv1.DiskUsage{
							{
								Path:  "/mnt",
								Total: 1000000,
								Used:  2000000,
							},
						},
						LoadAvg_1M:           1.0,
						LoadAvg_5M:           0.9,
						LoadAvg_15M:          0.8,
						NetworkBytesSent:     1024,
						NetworkBytesReceived: 2048,
						Timestamp:            timestamppb.New(ts),
					},
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			grpcClient := mocks.NewGRPCClient(t)
			grpcClient.EXPECT().
				PostMetrics(mock.Anything, mock.Anything).
				Run(func(_ context.Context, req *agentv1.PostMetricsRequest, _ ...grpc.CallOption) {
					assert.Empty(t, cmp.Diff(tc.wantReq, req, protocmp.Transform()), "metrics request does not match expectations")
				}).
				Return(&agentv1.PostMetricsResponse{}, nil)

			cloudProvider := mocks.NewCloudProvider(t)
			cloudProvider.EXPECT().Name().Return("aws")
			cloudProvider.EXPECT().GetInstanceID().Return("i-1234567890")

			client := agent.NewAPIClient(grpcClient, cloudProvider, agent.Config{})

			err := client.PostMetrics(t.Context(), tc.payload)
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tc.wantErr)
			}
		})
	}
}

func TestClientRecordActionOutcome(t *testing.T) {
	stackID := uuid.MustParse("7cc5532a-0466-4d04-b965-ebe7ea42d366")

	testCases := []struct {
		name       string
		actionID   string
		actionType types.ActionType
		labels     map[string]any
		actionErr  error
		wantReq    *agentv1.RecordActionOutcomeRequest
		wantErr    string
	}{
		{
			name:       "success",
			actionID:   "123",
			actionType: "backup",
			labels:     map[string]any{"foo": "bar"},
			wantReq: &agentv1.RecordActionOutcomeRequest{
				StackId:    stackID.String(),
				ActionId:   "123",
				ActionType: "backup",
				Outcome:    agentv1.ActionOutcome_ACTION_OUTCOME_SUCCESS,
				LabelsJson: `{"foo":"bar"}`,
				NodeIdentity: &agentv1.NodeIdentity{
					CloudProvider:   agentv1.CloudProvider_CLOUD_PROVIDER_AWS,
					CloudInstanceId: "i-1234567890",
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			grpcClient := mocks.NewGRPCClient(t)
			grpcClient.EXPECT().
				RecordActionOutcome(mock.Anything, mock.Anything).
				Run(func(_ context.Context, req *agentv1.RecordActionOutcomeRequest, _ ...grpc.CallOption) {
					assert.Empty(
						t,
						cmp.Diff(
							tc.wantReq,
							req,
							protocmp.Transform(),
							protocmp.IgnoreFields(&agentv1.RecordActionOutcomeRequest{}, "timestamp"),
						),
						"record action outcome request does not match expectations",
					)
				}).
				Return(&agentv1.RecordActionOutcomeResponse{}, nil)

			cloudProvider := mocks.NewCloudProvider(t)
			cloudProvider.EXPECT().Name().Return("aws")
			cloudProvider.EXPECT().GetInstanceID().Return("i-1234567890")

			client := agent.NewAPIClient(grpcClient, cloudProvider, agent.Config{StackID: stackID})

			err := client.RecordActionOutcome(t.Context(), tc.actionID, tc.actionType, tc.labels, tc.actionErr)
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tc.wantErr)
			}
		})
	}
}

func TestClientRegisterNode(t *testing.T) {
	stackID := uuid.MustParse("9ef35497-8282-4f8a-82ac-3eea30df99b1")

	testCases := []struct {
		name     string
		nodeInfo agent.NodeInfo
		wantReq  *agentv1.RegisterNodeRequest
		wantErr  string
	}{
		{
			name: "success",
			nodeInfo: agent.NodeInfo{
				Hostname:        "test-host",
				PrivateIPv4:     "10.0.0.1",
				CloudProvider:   "aws",
				CloudInstanceID: "i-1234567890",
				CloudRegion:     "eu-west-1",
			},
			wantReq: &agentv1.RegisterNodeRequest{
				StackId: stackID.String(),
				Node: &agentv1.Node{
					NodeIdentity: &agentv1.NodeIdentity{
						CloudProvider:   agentv1.CloudProvider_CLOUD_PROVIDER_AWS,
						CloudInstanceId: "i-1234567890",
					},
					Hostname:    "test-host",
					PrivateIpv4: "10.0.0.1",
					CloudRegion: "eu-west-1",
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			grpcClient := mocks.NewGRPCClient(t)
			grpcClient.EXPECT().
				RegisterNode(mock.Anything, mock.Anything).
				Run(func(_ context.Context, req *agentv1.RegisterNodeRequest, _ ...grpc.CallOption) {
					assert.Empty(
						t,
						cmp.Diff(
							tc.wantReq,
							req,
							protocmp.Transform(),
						),
						"register node request does not match expectations",
					)
				}).
				Return(&agentv1.RegisterNodeResponse{
					NodeConfig: &agentv1.NodeConfig{
						StackConfig: &agentv1.NodeConfig_Openbao{
							Openbao: &openbaov1.Config{
								SnapshotConfig: &openbaov1.SnapshotConfig{PeriodicIntervalSeconds: 3600},
							},
						},
					},
				}, nil)

			cloudProvider := mocks.NewCloudProvider(t)
			cloudProvider.EXPECT().Name().Return("aws")
			cloudProvider.EXPECT().GetInstanceID().Return("i-1234567890")
			cloudProvider.EXPECT().GetRegion().Return("eu-west-1")

			client := agent.NewAPIClient(grpcClient, cloudProvider, agent.Config{StackID: stackID})

			resp, err := client.RegisterNode(t.Context(), tc.nodeInfo)
			_ = resp
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tc.wantErr)
			}
		})
	}
}
