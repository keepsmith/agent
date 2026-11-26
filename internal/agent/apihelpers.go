// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"fmt"

	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/keepsmith/agent/internal/generated/grpc/agent/v1"
	sharedv1 "github.com/keepsmith/agent/internal/generated/grpc/shared/v1"
	"github.com/keepsmith/agent/internal/types"
)

func buildRegisterNodeRequest(cloudProvider types.CloudProvider, node types.Node) (*agentv1.RegisterNodeRequest, error) {
	var role agentv1.NodeRole
	switch node.Role {
	case types.NodeRoleAgent:
		role = agentv1.NodeRole_NODE_ROLE_AGENT
	case types.NodeRoleStack:
		role = agentv1.NodeRole_NODE_ROLE_STACK
	default:
		return nil, fmt.Errorf("unknown node role: %s", node.Role)
	}

	return &agentv1.RegisterNodeRequest{
		Node: &agentv1.Node{
			NodeIdentity: &sharedv1.NodeIdentity{
				CloudProvider:   buildCloudProvider(cloudProvider.Name()),
				CloudInstanceId: node.CloudInstanceID,
			},
			Role:         role,
			Hostname:     node.Hostname,
			PrivateIpv4:  node.PrivateIPV4,
			CloudRegion:  node.CloudRegion,
			InstanceType: node.InstanceType,
		},
	}, nil
}

func buildPostMetricsRequest(cloudProvider types.CloudProvider, payload MetricsPayload) (*agentv1.PostNodeMetricsRequest, error) {
	nodeMetrics, err := buildNodeMetrics(payload.Metrics)
	if err != nil {
		return nil, fmt.Errorf("build metrics: %w", err)
	}

	return &agentv1.PostNodeMetricsRequest{
		AgentVersion: payload.AgentVersion,
		AgentIdentity: &sharedv1.NodeIdentity{
			CloudProvider:   buildCloudProvider(cloudProvider.Name()),
			CloudInstanceId: cloudProvider.GetInstanceID(),
		},
		NodeMetrics: nodeMetrics,
	}, nil
}

func buildNodeMetrics(nodeMetrics []Metrics) ([]*agentv1.NodeMetrics, error) {
	metrics := make([]*agentv1.NodeMetrics, 0, len(nodeMetrics))

	for _, m := range nodeMetrics {
		diskUsages := make([]*agentv1.DiskUsage, 0, len(m.DiskUsage))
		for _, usage := range m.DiskUsage {
			diskUsages = append(diskUsages, &agentv1.DiskUsage{
				Path:  usage.Path,
				Total: usage.Total,
				Used:  usage.Used,
			})
		}

		metrics = append(metrics, &agentv1.NodeMetrics{
			NodeIdentity: &sharedv1.NodeIdentity{
				CloudProvider:   buildCloudProvider(m.Node.CloudProvider),
				CloudInstanceId: m.Node.CloudInstanceID,
			},
			CpuPercent:           m.CPUPercent,
			MemoryUsedBytes:      m.MemoryUsedBytes,
			MemoryTotalBytes:     m.MemoryTotalBytes,
			DiskUsages:           diskUsages,
			LoadAvg_1M:           m.LoadAverage1m,
			LoadAvg_5M:           m.LoadAverage5m,
			LoadAvg_15M:          m.LoadAverage15m,
			NetworkTxBytesPerSec: m.NetworkTxBytesPerSec,
			NetworkRxBytesPerSec: m.NetworkRxBytesPerSec,
			Timestamp:            timestamppb.New(m.Timestamp),
		})
	}

	return metrics, nil
}

func buildCloudProvider(cp string) sharedv1.CloudProvider {
	switch cp {
	case "local":
		return sharedv1.CloudProvider_CLOUD_PROVIDER_LOCAL
	case "aws":
		return sharedv1.CloudProvider_CLOUD_PROVIDER_AWS
	default:
		return sharedv1.CloudProvider_CLOUD_PROVIDER_UNSPECIFIED
	}
}
