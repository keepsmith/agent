// SPDX-License-Identifier: MPL-2.0

package agent_test

import (
	"bytes"
	"cmp"
	_ "embed"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/keepsmith/agent/internal/agent"
	"github.com/keepsmith/agent/internal/generated/mocks"
	"github.com/keepsmith/agent/internal/types"
)

//go:embed testdata/metrics1.txt
var metricsResponse1 []byte

//go:embed testdata/metrics2.txt
var metricsResponse2 []byte

//go:embed testdata/metrics3.txt
var metricsResponse3 []byte

//go:embed testdata/metrics4.txt
var metricsResponse4 []byte

//go:embed testdata/metrics5.txt
var metricsResponse5 []byte

//go:embed testdata/metrics6.txt
var metricsResponse6 []byte

const (
	metricsResponse1ScrapeUnixSeconds = 1.7886843353518355e9
	metricsResponse2ScrapeUnixSeconds = 1.7886843420368242e9
	metricsResponse3ScrapeUnixSeconds = 1.7886843510548375e9
	metricsResponse4ScrapeUnixSeconds = 1.7886863707493525e9
	metricsResponse6ScrapeUnixSeconds = 1.7886971973538883e9
)

const nodeExporterContentType = "text/plain; version=0.0.4; charset=utf-8; escaping=underscores"

func TestCollector(t *testing.T) {
	selfNode := buildNode(3, types.NodeRoleAgent)

	metricsResponses := map[string][]byte{
		"ip-10-0-0-1.eu-central-1.compute.internal:9100": metricsResponse1,
		"ip-10-0-0-2.eu-central-1.compute.internal:9100": metricsResponse2,
		"ip-10-0-0-3.eu-central-1.compute.internal:9100": metricsResponse3,
		"127.0.0.1:9100": metricsResponse4,
	}

	cloudProvider := mocks.NewCloudProvider(t)
	cloudProvider.EXPECT().GetNodes(mock.Anything, "abcdef").Return([]types.Node{
		buildNode(0, types.NodeRoleStack),
		buildNode(1, types.NodeRoleStack),
		buildNode(2, types.NodeRoleStack),
		selfNode,
	}, nil)
	cloudProvider.EXPECT().GetInstanceID().Return(selfNode.CloudInstanceID)

	responseFor := func(req *http.Request) (*http.Response, error) {
		metricsResponse, ok := metricsResponses[req.Host]
		require.True(t, ok, "did not find metrics response")

		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader(metricsResponse)),
			Header:     http.Header{"Content-Type": {nodeExporterContentType}},
		}, nil
	}

	localHTTPClient := mocks.NewHTTPClient(t)
	localHTTPClient.EXPECT().Do(mock.MatchedBy(func(req *http.Request) bool {
		return req.URL.Scheme == "http" && req.URL.Host == "127.0.0.1:9100"
	})).RunAndReturn(responseFor).Once()

	remoteHTTPClient := mocks.NewHTTPClient(t)
	remoteHTTPClient.EXPECT().Do(mock.MatchedBy(func(req *http.Request) bool {
		return req.URL.Scheme == "https" && req.URL.Host != "127.0.0.1:9100"
	})).RunAndReturn(responseFor).Times(3)

	cfg := agent.Config{StackID: "abcdef", CollectMetricsTimeout: 500 * time.Millisecond}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))

	collector := agent.NewCollector(cloudProvider, agent.NodeExporterHTTPClients{
		Local:  localHTTPClient,
		Remote: remoteHTTPClient,
	}, cfg, logger)

	nodeMetrics, err := collector.CollectMetrics(t.Context())
	require.NoError(t, err)

	require.Len(t, nodeMetrics, 4)

	slices.SortFunc(nodeMetrics, func(a, b agent.Metrics) int {
		return cmp.Compare(a.Node.CloudInstanceID, b.Node.CloudInstanceID)
	})

	node0 := nodeMetrics[0]
	assert.Equal(t, scrapeTime(metricsResponse1ScrapeUnixSeconds), node0.Timestamp)
	assert.Zero(t, node0.CPUPercent)
	assert.Equal(t, uint64(13052219392), node0.MemoryUsedBytes)
	assert.Equal(t, uint64(16403406848), node0.MemoryTotalBytes)
	assert.Equal(t, []agent.DiskUsage{
		{Path: "/", Total: 987084353536, Used: 155109490688},
		{Path: "/efi", Total: 2143281152, Used: 138326016},
	}, node0.DiskUsage)
	assert.InEpsilon(t, 0.93, node0.LoadAverage1m, 0.0001)
	assert.InEpsilon(t, 2.56, node0.LoadAverage5m, 0.0001)
	assert.InEpsilon(t, 3.13, node0.LoadAverage15m, 0.0001)
	assert.Zero(t, node0.NetworkTxBytesPerSec)
	assert.Zero(t, node0.NetworkRxBytesPerSec)

	node1 := nodeMetrics[1]
	assert.Equal(t, scrapeTime(metricsResponse2ScrapeUnixSeconds), node1.Timestamp)
	assert.Zero(t, node1.CPUPercent)
	assert.Equal(t, uint64(13049348096), node1.MemoryUsedBytes)
	assert.Equal(t, uint64(16403406848), node1.MemoryTotalBytes)
	assert.Equal(t, []agent.DiskUsage{
		{Path: "/", Total: 987084353536, Used: 155109593088},
		{Path: "/efi", Total: 2143281152, Used: 138326016},
	}, node1.DiskUsage)
	assert.InEpsilon(t, float64(1), node1.LoadAverage1m, 0.0001)
	assert.InEpsilon(t, 2.52, node1.LoadAverage5m, 0.0001)
	assert.InEpsilon(t, 3.11, node1.LoadAverage15m, 0.0001)
	assert.Zero(t, node1.NetworkTxBytesPerSec)
	assert.Zero(t, node1.NetworkRxBytesPerSec)

	node2 := nodeMetrics[2]
	assert.Equal(t, scrapeTime(metricsResponse3ScrapeUnixSeconds), node2.Timestamp)
	assert.Zero(t, node2.CPUPercent)
	assert.Equal(t, uint64(13042958336), node2.MemoryUsedBytes)
	assert.Equal(t, uint64(16403406848), node2.MemoryTotalBytes)
	assert.Equal(t, []agent.DiskUsage{
		{Path: "/", Total: 987084353536, Used: 155109695488},
		{Path: "/efi", Total: 2143281152, Used: 138326016},
	}, node2.DiskUsage)
	assert.InEpsilon(t, 0.92, node2.LoadAverage1m, 0.0001)
	assert.InEpsilon(t, 2.48, node2.LoadAverage5m, 0.0001)
	assert.InEpsilon(t, 3.09, node2.LoadAverage15m, 0.0001)
	assert.Zero(t, node2.NetworkTxBytesPerSec)
	assert.Zero(t, node2.NetworkRxBytesPerSec)

	node3 := nodeMetrics[3]
	assert.Equal(t, scrapeTime(metricsResponse4ScrapeUnixSeconds), node3.Timestamp)
	assert.Zero(t, node3.CPUPercent)
	assert.Equal(t, uint64(13242589184), node3.MemoryUsedBytes)
	assert.Equal(t, uint64(16403406848), node3.MemoryTotalBytes)
	assert.Equal(t, []agent.DiskUsage{
		{Path: "/", Total: 987084353536, Used: 155375218688},
		{Path: "/efi", Total: 2143281152, Used: 138326016},
	}, node3.DiskUsage)
	assert.InEpsilon(t, 1.79, node3.LoadAverage1m, 0.0001)
	assert.InEpsilon(t, 1.08, node3.LoadAverage5m, 0.0001)
	assert.InEpsilon(t, 1.2, node3.LoadAverage15m, 0.0001)
	assert.Zero(t, node3.NetworkTxBytesPerSec)
	assert.Zero(t, node3.NetworkRxBytesPerSec)
}

func TestCollectorAccumulateCPUNetwork(t *testing.T) {
	cloudProvider := mocks.NewCloudProvider(t)
	cloudProvider.EXPECT().GetNodes(mock.Anything, "abcdef").Return([]types.Node{
		buildNode(0, types.NodeRoleStack),
	}, nil)
	cloudProvider.EXPECT().GetInstanceID().Return("i-self")

	httpClient := mocks.NewHTTPClient(t)
	httpClient.EXPECT().Do(mock.Anything).RunAndReturn(func(_ *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader(metricsResponse5)),
			Header:     http.Header{"Content-Type": {nodeExporterContentType}},
		}, nil
	}).Once()
	httpClient.EXPECT().Do(mock.Anything).RunAndReturn(func(_ *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader(metricsResponse6)),
			Header:     http.Header{"Content-Type": {nodeExporterContentType}},
		}, nil
	}).Once()

	cfg := agent.Config{StackID: "abcdef", CollectMetricsTimeout: 500 * time.Millisecond}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))

	collector := agent.NewCollector(cloudProvider, agent.NodeExporterHTTPClients{
		Local:  mocks.NewHTTPClient(t),
		Remote: httpClient,
	}, cfg, logger)

	// Collect twice, to accumulate CPU and network metrics
	_, err := collector.CollectMetrics(t.Context())
	require.NoError(t, err)
	nodeMetrics, err := collector.CollectMetrics(t.Context())
	require.NoError(t, err)

	require.Len(t, nodeMetrics, 1)

	node0 := nodeMetrics[0]
	assert.Equal(t, scrapeTime(metricsResponse6ScrapeUnixSeconds), node0.Timestamp)
	assert.InEpsilon(t, 12.065148639970676, node0.CPUPercent, 0.00000001)
	assert.Equal(t, uint64(13007695872), node0.MemoryUsedBytes)
	assert.Equal(t, uint64(16403406848), node0.MemoryTotalBytes)
	assert.Equal(t, []agent.DiskUsage{
		{Path: "/", Total: 987084353536, Used: 155987558400},
		{Path: "/efi", Total: 2143281152, Used: 138326016},
	}, node0.DiskUsage)
	assert.InEpsilon(t, 0.51, node0.LoadAverage1m, 0.001)
	assert.InEpsilon(t, 0.92, node0.LoadAverage5m, 0.001)
	assert.InEpsilon(t, 1.11, node0.LoadAverage15m, 0.001)
	assert.InEpsilon(t, 3080.6139962633406, node0.NetworkTxBytesPerSec, 0.00000001)
	assert.InEpsilon(t, 858.8727762117205, node0.NetworkRxBytesPerSec, 0.00000001)
}

func buildNode(index int, role types.NodeRole) types.Node {
	return types.Node{
		CloudInstanceID: fmt.Sprintf("i-%06d", index),
		CloudProvider:   "aws",
		CloudRegion:     "eu-central-1",
		Hostname:        fmt.Sprintf("ip-10-0-0-%d.eu-central-1.compute.internal", index+1),
		InstanceType:    "t3.small",
		PrivateIPV4:     fmt.Sprintf("10.0.0.%d", index+1),
		Role:            role,
	}
}

func scrapeTime(seconds float64) time.Time {
	return time.Unix(0, int64(seconds*float64(time.Second)))
}
