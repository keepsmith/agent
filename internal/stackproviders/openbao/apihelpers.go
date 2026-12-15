// SPDX-License-Identifier: MPL-2.0

package openbao

import (
	"math"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/keepsmith/agent/internal/buildinfo"
	agentv1 "github.com/keepsmith/agent/internal/generated/grpc/agent/v1"
	openbaov1 "github.com/keepsmith/agent/internal/generated/grpc/openbao/v1"
	sharedv1 "github.com/keepsmith/agent/internal/generated/grpc/shared/v1"
	"github.com/keepsmith/agent/internal/types"
)

func buildPostMetricsRequest(cloudProvider types.CloudProvider, metrics Metrics) (*agentv1.PostStackMetricsRequest, error) {
	nodes := make([]*openbaov1.NodeMetrics, 0, len(metrics.HealthResponses))

	for cloudInstanceID, healthResult := range metrics.HealthResponses {
		var health *openbaov1.Health
		var healthErr string

		if h, err := healthResult.Explode(); err != nil {
			healthErr = err.Error()
		} else {
			health = &openbaov1.Health{
				Initialized: h.Initialized,
				Sealed:      h.Sealed,
				Standby:     h.Standby,
				Version:     h.Version,
				ClusterId:   h.ClusterID,
			}
		}

		nodes = append(nodes, &openbaov1.NodeMetrics{
			NodeIdentity: &sharedv1.NodeIdentity{
				CloudProvider:   buildCloudProviderPb(cloudProvider.Name()),
				CloudInstanceId: cloudInstanceID,
			},
			Health:      health,
			HealthError: healthErr,
		})
	}

	var raftState *openbaov1.RaftState
	var raftStateErr string

	if rs, err := metrics.RaftState.Explode(); err != nil {
		raftStateErr = err.Error()
	} else {
		servers := make(map[string]*openbaov1.RaftStateServer, len(rs.Data.Servers))
		for id, srv := range rs.Data.Servers {
			servers[id] = &openbaov1.RaftStateServer{
				Healthy:    srv.Healthy,
				NodeStatus: srv.NodeStatus,
			}
		}

		raftState = &openbaov1.RaftState{
			Healthy:          rs.Data.Healthy,
			Leader:           rs.Data.Leader,
			FailureTolerance: intToInt32(rs.Data.FailureTolerance),
			Servers:          servers,
			Voters:           rs.Data.Voters,
		}
	}

	return &agentv1.PostStackMetricsRequest{
		AgentVersion: buildinfo.String(),
		AgentIdentity: &sharedv1.NodeIdentity{
			CloudProvider:   buildCloudProviderPb(cloudProvider.Name()),
			CloudInstanceId: cloudProvider.GetInstanceID(),
		},
		Metrics: &agentv1.PostStackMetricsRequest_Openbao{
			Openbao: &openbaov1.Metrics{
				RaftState:      raftState,
				RaftStateError: raftStateErr,
				Nodes:          nodes,
			},
		},
		Timestamp: timestamppb.Now(),
	}, nil
}

func intToInt32(v int) int32 {
	return int32(min(v, math.MaxInt32)) //nolint:gosec // Never returns > MaxInt32
}
