package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/stackforger/agent/internal/generated/grpc/agent/v1"
)

// APIClient is a client for interacting with the Stackforger API.
type APIClient interface {
	PostMetrics(ctx context.Context, in *agentv1.PostMetricsRequest, opts ...grpc.CallOption) (*agentv1.PostMetricsResponse, error)
}

// Client is a metrics HTTP client.
//
// It is only safe to use from a single goroutine (unless we add a mutex on currentDelay).
type Client struct {
	apiClient    APIClient
	currentDelay time.Duration
}

// NewClient returns a new Client.
func NewClient(apiClient APIClient) *Client {
	return &Client{apiClient: apiClient}
}

// SendMetrics sends metrics using the API client. If sending fails, the backoff delay that can be used for delaying a
// retry is incremented appropriately. Otherwise, the backoff delay is reset.
func (c *Client) SendMetrics(ctx context.Context, payload MetricsPayload) error {
	req, err := buildRequest(payload)
	if err != nil {
		// TODO: not retriable
		return fmt.Errorf("build payload: %w", err)
	}

	_, err = c.apiClient.PostMetrics(ctx, req)
	if err != nil {
		c.increaseBackoff()
		return fmt.Errorf("post request: %w", err)
	}

	c.resetBackoff()
	return nil
}

// GetBackoffDelay returns the current backoff for the client.
func (c *Client) GetBackoffDelay() time.Duration {
	return c.currentDelay
}

func (c *Client) increaseBackoff() {
	if c.currentDelay == 0 {
		c.currentDelay = MinBackoff
	} else {
		c.currentDelay = time.Duration(math.Min(
			float64(c.currentDelay*2),
			float64(MaxBackoff),
		))
	}
	// Add jitter: +/- 10%
	jitter := float64(c.currentDelay) * 0.1 * (rand.Float64()*2 - 1) //nolint:gosec // Cryptographically secure random number not required here.
	c.currentDelay += time.Duration(jitter)
}

func (c *Client) resetBackoff() {
	c.currentDelay = 0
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
