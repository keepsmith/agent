package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/stackforger/agent/internal/generated/grpc/agent/v1"
)

// APIClient is a client for interacting with the Stackforger API.
type APIClient interface {
	PostMetrics(ctx context.Context, in *agentv1.PostMetricsRequest, opts ...grpc.CallOption) (*agentv1.PostMetricsResponse, error)
}

// Client is a metrics client.
type Client struct {
	apiClient APIClient
}

// NewClient returns a new Client.
func NewClient(apiClient APIClient) *Client {
	return &Client{apiClient: apiClient}
}

// ErrRetriable is an error that can (and should) be retried.
var ErrRetriable = errors.New("retriable")

// SendMetrics sends metrics using the API client.
func (c *Client) SendMetrics(ctx context.Context, payload MetricsPayload) error {
	req, err := buildRequest(payload)
	if err != nil {
		return fmt.Errorf("build payload: %w", err)
	}

	_, err = c.apiClient.PostMetrics(ctx, req)
	if err != nil {
		return fmt.Errorf("%w: post request: %w", ErrRetriable, err)
	}

	return nil
}

func buildRequest(payload MetricsPayload) (*agentv1.PostMetricsRequest, error) {
	var cloudProvider agentv1.CloudProvider
	if cp := payload.Node.CloudProvider; cp == "aws" {
		cloudProvider = agentv1.CloudProvider_CLOUD_PROVIDER_AWS
	} else {
		return nil, fmt.Errorf("unknown cloud provider: %s", cp)
	}

	metrics, err := buildMetrics(payload.Metrics)
	if err != nil {
		return nil, fmt.Errorf("build metrics: %w", err)
	}

	return &agentv1.PostMetricsRequest{
		StackId:      payload.StackID,
		AgentVersion: payload.AgentVersion,
		Node: &agentv1.Node{
			Hostname:        payload.Node.Hostname,
			PrivateIpv4:     payload.Node.PrivateIPv4,
			CloudProvider:   cloudProvider,
			CloudInstanceId: payload.Node.CloudInstanceID,
			CloudRegion:     payload.Node.CloudRegion,
		},
		Metrics: metrics,
	}, nil
}

func buildMetrics(inMetrics []Metrics) ([]*agentv1.Metrics, error) {
	metrics := make([]*agentv1.Metrics, 0, len(inMetrics))

	for _, m := range inMetrics {
		diskUsages := make([]*agentv1.DiskUsage, 0, len(m.DiskUsage))
		for _, usage := range diskUsages {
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
