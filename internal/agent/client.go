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

// Client is a wrapper around the gRPC API client.
type Client struct {
	apiClient types.APIClient
	cfg       Config
}

// NewClient returns a new Client.
func NewClient(apiClient types.APIClient, cfg Config) *Client {
	return &Client{apiClient: apiClient, cfg: cfg}
}

// ErrRetriable is an error that can (and should) be retried.
var ErrRetriable = errors.New("retriable")

// PostMetrics posts metrics using the API client.
func (c *Client) PostMetrics(ctx context.Context, payload MetricsPayload) error {
	req, err := buildRequest(payload, c.cfg)
	if err != nil {
		return fmt.Errorf("build payload: %w", err)
	}

	_, err = c.apiClient.PostMetrics(ctx, req)
	if err != nil {
		return fmt.Errorf("%w: post request: %w", ErrRetriable, err)
	}

	return nil
}

func buildRequest(payload MetricsPayload, cfg Config) (*agentv1.PostMetricsRequest, error) {
	metrics, err := buildMetrics(payload.Metrics)
	if err != nil {
		return nil, fmt.Errorf("build metrics: %w", err)
	}

	return &agentv1.PostMetricsRequest{
		StackId:      payload.StackID,
		AgentVersion: payload.AgentVersion,
		NodeIdentity: &agentv1.NodeIdentity{
			CloudProvider:   buildCloudProvider(cfg.CloudProvider),
			CloudInstanceId: cfg.CloudInstanceID,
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

// RecordActionOutcome records an action outcome using the API client.
func (c *Client) RecordActionOutcome(
	ctx context.Context,
	actionID string,
	actionType string,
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

	if _, err := c.apiClient.RecordActionOutcome(
		ctx,
		&agentv1.RecordActionOutcomeRequest{
			NodeIdentity: &agentv1.NodeIdentity{
				CloudProvider:   buildCloudProvider(c.cfg.CloudProvider),
				CloudInstanceId: c.cfg.CloudInstanceID,
			},
			ActionId:   actionID,
			ActionType: actionType,
			StackId:    c.cfg.StackID,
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
	if cp == "aws" {
		return agentv1.CloudProvider_CLOUD_PROVIDER_AWS
	}

	return agentv1.CloudProvider_CLOUD_PROVIDER_UNSPECIFIED
}

// RegisterNode fetches the node configuration using the provided API client.
func (c *Client) RegisterNode(ctx context.Context, nodeInfo NodeInfo) (types.NodeConfig, error) {
	resp, err := c.apiClient.RegisterNode(
		ctx,
		&agentv1.RegisterNodeRequest{
			StackId: c.cfg.StackID,
			Node: &agentv1.Node{
				NodeIdentity: &agentv1.NodeIdentity{
					CloudProvider:   buildCloudProvider(c.cfg.CloudProvider),
					CloudInstanceId: c.cfg.CloudInstanceID,
				},
				Hostname:    nodeInfo.Hostname,
				PrivateIpv4: nodeInfo.PrivateIPv4,
				CloudRegion: c.cfg.CloudRegion,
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
