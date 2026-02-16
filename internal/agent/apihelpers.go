package agent

import (
	"encoding/json"
	"fmt"

	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/stackforger/agent/internal/generated/grpc/agent/v1"
	sharedv1 "github.com/stackforger/agent/internal/generated/grpc/shared/v1"
	"github.com/stackforger/agent/internal/types"
)

func buildRegisterNodeRequest(cloudProvider types.CloudProvider, nodeInfo NodeInfo) *agentv1.RegisterNodeRequest {
	return &agentv1.RegisterNodeRequest{
		Node: &agentv1.Node{
			NodeIdentity: &sharedv1.NodeIdentity{
				CloudProvider:   buildCloudProvider(cloudProvider.Name()),
				CloudInstanceId: cloudProvider.GetInstanceID(),
			},
			Hostname:    nodeInfo.Hostname,
			PrivateIpv4: nodeInfo.PrivateIPv4,
			CloudRegion: cloudProvider.GetRegion(),
		},
	}
}

func buildClaimActionTriggerRequest(cloudProvider types.CloudProvider) *agentv1.ClaimActionTriggerRequest {
	return &agentv1.ClaimActionTriggerRequest{
		NodeIdentity: &sharedv1.NodeIdentity{
			CloudProvider:   buildCloudProvider(cloudProvider.Name()),
			CloudInstanceId: cloudProvider.GetInstanceID(),
		},
	}
}

func buildUnclaimActionTriggerRequest(cloudProvider types.CloudProvider, actionTriggerID string, triggerErr error) *agentv1.UnclaimActionTriggerRequest {
	var triggerErrVal string
	if triggerErr != nil {
		triggerErrVal = triggerErr.Error()
	}

	return &agentv1.UnclaimActionTriggerRequest{
		NodeIdentity: &sharedv1.NodeIdentity{
			CloudProvider:   buildCloudProvider(cloudProvider.Name()),
			CloudInstanceId: cloudProvider.GetInstanceID(),
		},
		ActionTriggerId: actionTriggerID,
		Error:           triggerErrVal,
	}
}

func buildRecordActionOutcomeRequest(
	cloudProvider types.CloudProvider,
	actionID string,
	actionType types.ActionType,
	labels map[string]any,
	actionErr error,
) (*agentv1.RecordActionOutcomeRequest, error) {
	outcome := agentv1.ActionOutcome_ACTION_OUTCOME_SUCCESS
	var actionErrStr string
	if actionErr != nil {
		outcome = agentv1.ActionOutcome_ACTION_OUTCOME_FAILED
		actionErrStr = actionErr.Error()
	}

	labelsJSON, err := json.Marshal(labels)
	if err != nil {
		return nil, actionErr
	}

	return &agentv1.RecordActionOutcomeRequest{
		NodeIdentity: &sharedv1.NodeIdentity{
			CloudProvider:   buildCloudProvider(cloudProvider.Name()),
			CloudInstanceId: cloudProvider.GetInstanceID(),
		},
		ActionId:   actionID,
		ActionType: string(actionType),
		Outcome:    outcome,
		LabelsJson: string(labelsJSON),
		Error:      actionErrStr,
		Timestamp:  timestamppb.Now(),
	}, nil
}

func buildPostMetricsRequest(cloudProvider types.CloudProvider, payload MetricsPayload) (*agentv1.PostMetricsRequest, error) {
	metrics, err := buildMetrics(payload.Metrics)
	if err != nil {
		return nil, fmt.Errorf("build metrics: %w", err)
	}

	return &agentv1.PostMetricsRequest{
		AgentVersion: payload.AgentVersion,
		NodeIdentity: &sharedv1.NodeIdentity{
			CloudProvider:   buildCloudProvider(cloudProvider.Name()),
			CloudInstanceId: cloudProvider.GetInstanceID(),
		},
		Metrics: metrics,
	}, nil
}

func buildMetrics(inMetrics []Metrics) ([]*agentv1.Metrics, error) {
	metrics := make([]*agentv1.Metrics, 0, len(inMetrics))

	for _, m := range inMetrics {
		diskUsages := make([]*agentv1.DiskUsage, 0, len(m.DiskUsage))
		for _, usage := range m.DiskUsage {
			diskUsages = append(diskUsages, &agentv1.DiskUsage{
				Path:  usage.Path,
				Total: usage.Total,
				Used:  usage.Used,
			})
		}

		var customMetricsJSON []byte
		if len(m.CustomMetrics) > 0 {
			var err error
			customMetricsJSON, err = json.Marshal(m.CustomMetrics)
			if err != nil {
				return nil, fmt.Errorf("marshal custom metrics: %w", err)
			}
		}

		metrics = append(metrics, &agentv1.Metrics{
			CpuPercent:           m.CPUPercent,
			MemoryUsedBytes:      m.MemoryUsedBytes,
			MemoryTotalBytes:     m.MemoryTotalBytes,
			DiskUsages:           diskUsages,
			LoadAvg_1M:           m.LoadAverage1m,
			LoadAvg_5M:           m.LoadAverage5m,
			LoadAvg_15M:          m.LoadAverage15m,
			NetworkBytesSent:     m.NetworkBytesSent,
			NetworkBytesReceived: m.NetworkBytesRecv,
			CustomMetricsJson:    string(customMetricsJSON),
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
