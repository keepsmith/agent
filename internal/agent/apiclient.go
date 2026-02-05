package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/stackforger/agent/internal/generated/grpc/agent/v1"
	"github.com/stackforger/agent/internal/types"
)

// CloudInfoProvider returns information about a cloud provider.
type CloudInfoProvider interface {
	Name() string
	GetInstanceID() string
	GetRegion() string
}

// APIClient is a wrapper around the gRPC API client.
type APIClient struct {
	grpcClient        types.GRPCClient
	cloudInfoProvider CloudInfoProvider
	cfg               Config
}

// NewAPIClient returns a new *APIClient.
func NewAPIClient(
	grpcClient types.GRPCClient,
	cloudInfoProvider CloudInfoProvider,
	cfg Config,
) *APIClient {
	return &APIClient{
		grpcClient:        grpcClient,
		cloudInfoProvider: cloudInfoProvider,
		cfg:               cfg,
	}
}

// ErrRetriable is an error that can (and should) be retried.
var ErrRetriable = errors.New("retriable")

// PostMetrics posts metrics using the API client.
func (c *APIClient) PostMetrics(ctx context.Context, payload MetricsPayload) error {
	req, err := c.buildRequest(payload)
	if err != nil {
		return fmt.Errorf("build payload: %w", err)
	}

	_, err = c.grpcClient.PostMetrics(ctx, req)
	if err != nil {
		return fmt.Errorf("%w: post request: %w", ErrRetriable, err)
	}

	return nil
}

func (c *APIClient) buildRequest(payload MetricsPayload) (*agentv1.PostMetricsRequest, error) {
	metrics, err := buildMetrics(payload.Metrics)
	if err != nil {
		return nil, fmt.Errorf("build metrics: %w", err)
	}

	return &agentv1.PostMetricsRequest{
		StackId:      payload.StackID,
		AgentVersion: payload.AgentVersion,
		NodeIdentity: &agentv1.NodeIdentity{
			CloudProvider:   buildCloudProvider(c.cloudInfoProvider.Name()),
			CloudInstanceId: c.cloudInfoProvider.GetInstanceID(),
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

// ClaimActionTrigger attempts to claim an ActionTrigger using the gRPC client.
// If the claim succeeds, the claim and true is returned. If there is nothing to
// claim but no error, a zero value and false is returned.
func (c *APIClient) ClaimActionTrigger(ctx context.Context) (types.ActionTrigger, bool, error) {
	resp, err := c.grpcClient.ClaimActionTrigger(ctx, &agentv1.ClaimActionTriggerRequest{
		NodeIdentity: &agentv1.NodeIdentity{
			CloudProvider:   buildCloudProvider(c.cloudInfoProvider.Name()),
			CloudInstanceId: c.cloudInfoProvider.GetInstanceID(),
		},
		StackId: c.cfg.StackID.String(),
	})
	if err != nil {
		return types.ActionTrigger{}, false, fmt.Errorf("claim action trigger: %w", err)
	}
	if resp.GetActionTrigger() == nil {
		return types.ActionTrigger{}, false, nil
	}

	return types.ActionTrigger{
		ID:   resp.GetActionTrigger().GetId(),
		Type: types.ActionType(resp.GetActionTrigger().GetActionType()),
		Body: resp.GetActionTrigger().GetBody(),
	}, true, nil
}

// UnclaimActionTrigger attempts to unclaim an action trigger using the gRPC
// client.
func (c *APIClient) UnclaimActionTrigger(ctx context.Context, actionTriggerID string, triggerErr error) error {
	var triggerErrVal string
	if triggerErr != nil {
		triggerErrVal = triggerErr.Error()
	}

	_, err := c.grpcClient.UnclaimActionTrigger(ctx, &agentv1.UnclaimActionTriggerRequest{
		NodeIdentity: &agentv1.NodeIdentity{
			CloudProvider:   buildCloudProvider(c.cloudInfoProvider.Name()),
			CloudInstanceId: c.cloudInfoProvider.GetInstanceID(),
		},
		ActionTriggerId: actionTriggerID,
		Error:           triggerErrVal,
	})
	if err != nil {
		return fmt.Errorf("unclaim action trigger: %w", err)
	}

	return nil
}

// RecordActionOutcome records an action outcome using the API client.
func (c *APIClient) RecordActionOutcome(
	ctx context.Context,
	actionID string,
	actionType types.ActionType,
	labels map[string]any,
	err error,
) error {
	outcome := agentv1.ActionOutcome_ACTION_OUTCOME_SUCCESS
	var errString string
	if err != nil {
		outcome = agentv1.ActionOutcome_ACTION_OUTCOME_FAILED
		errString = err.Error()
	}

	labelsJSON, err := json.Marshal(labels)
	if err != nil {
		return err
	}

	if _, err := c.grpcClient.RecordActionOutcome(
		ctx,
		&agentv1.RecordActionOutcomeRequest{
			NodeIdentity: &agentv1.NodeIdentity{
				CloudProvider:   buildCloudProvider(c.cloudInfoProvider.Name()),
				CloudInstanceId: c.cloudInfoProvider.GetInstanceID(),
			},
			ActionId:   actionID,
			ActionType: string(actionType),
			StackId:    c.cfg.StackID.String(),
			Outcome:    outcome,
			LabelsJson: string(labelsJSON),
			Error:      errString,
			Timestamp:  timestamppb.Now(),
		},
	); err != nil {
		return err
	}

	return nil
}

func buildCloudProvider(cp string) agentv1.CloudProvider {
	switch cp {
	case "local":
		return agentv1.CloudProvider_CLOUD_PROVIDER_LOCAL
	case "aws":
		return agentv1.CloudProvider_CLOUD_PROVIDER_AWS
	default:
		return agentv1.CloudProvider_CLOUD_PROVIDER_UNSPECIFIED
	}
}

// RegisterNode fetches the node configuration using the provided API client.
func (c *APIClient) RegisterNode(ctx context.Context, nodeInfo NodeInfo) (types.NodeConfig, error) {
	resp, err := c.grpcClient.RegisterNode(
		ctx,
		&agentv1.RegisterNodeRequest{
			StackId: c.cfg.StackID.String(),
			Node: &agentv1.Node{
				NodeIdentity: &agentv1.NodeIdentity{
					CloudProvider:   buildCloudProvider(c.cloudInfoProvider.Name()),
					CloudInstanceId: c.cloudInfoProvider.GetInstanceID(),
				},
				Hostname:    nodeInfo.Hostname,
				PrivateIpv4: nodeInfo.PrivateIPv4,
				CloudRegion: c.cloudInfoProvider.GetRegion(),
			},
		},
	)
	if err != nil {
		return types.NodeConfig{}, err
	}

	switch stackCfg := resp.GetNodeConfig().GetStackConfig().(type) {
	case *agentv1.NodeConfig_Openbao:
		return types.NodeConfig{StackConfig: stackCfg.Openbao}, nil
	default:
		return types.NodeConfig{}, fmt.Errorf("unknown stack config type")
	}
}
