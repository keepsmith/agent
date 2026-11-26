// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	promclientmodel "github.com/prometheus/client_model/go"
	promexpfmt "github.com/prometheus/common/expfmt"
	promcommonmodel "github.com/prometheus/common/model"

	"github.com/keepsmith/agent/internal/types"
)

// DiskUsage holds disk usage data.
type DiskUsage struct {
	Path  string
	Total uint64
	Used  uint64
}

// Metrics holds per-node metrics.
type Metrics struct {
	Node                 types.Node
	Timestamp            time.Time
	CPUPercent           float64
	MemoryUsedBytes      uint64
	MemoryTotalBytes     uint64
	DiskUsage            []DiskUsage
	LoadAverage1m        float64
	LoadAverage5m        float64
	LoadAverage15m       float64
	NetworkTxBytesPerSec float64
	NetworkRxBytesPerSec float64
}

// MetricsPayload wraps all node metrics data for transport.
type MetricsPayload struct {
	AgentVersion string
	Metrics      []Metrics
}

// MetricsCollector collects node metrics.
type MetricsCollector interface {
	CollectMetrics(ctx context.Context) ([]Metrics, error)
}

type metricsSample struct {
	timestamp      time.Time
	cpuTotalSecs   float64
	cpuIdleSecs    float64
	networkRxBytes float64
	networkTxBytes float64
}

// NodeExporterHTTPClients are the clients used to scrape local and remote
// node_exporter instances.
type NodeExporterHTTPClients struct {
	Local  types.HTTPClient
	Remote types.HTTPClient
}

// Collector collects metrics.
type Collector struct {
	cloudProvider           types.CloudProvider
	nodeExporterHTTPClients NodeExporterHTTPClients
	cfg                     Config
	logger                  *slog.Logger
	mu                      sync.Mutex
	previous                map[string]metricsSample
}

// NewCollector builds a new [*Collector].
func NewCollector(
	cloudProvider types.CloudProvider,
	nodeExporterHTTPClients NodeExporterHTTPClients,
	cfg Config,
	logger *slog.Logger,
) *Collector {
	return &Collector{
		cloudProvider:           cloudProvider,
		nodeExporterHTTPClients: nodeExporterHTTPClients,
		cfg:                     cfg,
		logger:                  logger,
		previous:                make(map[string]metricsSample),
	}
}

// CollectMetrics implements [MetricsCollector].
func (c *Collector) CollectMetrics(ctx context.Context) ([]Metrics, error) {
	const nodeExporterPort = 9100
	const metricsPath = "/metrics"

	nodes, err := c.cloudProvider.GetNodes(ctx, c.cfg.StackID)
	if err != nil {
		return nil, fmt.Errorf("get nodes: %w", err)
	}

	// Allow extra milliseconds, for collecting and processing the goroutines.
	// There is no I/O here, a static 250ms is more than adequate.
	ctx, cancel := context.WithTimeout(ctx, c.cfg.CollectMetricsTimeout+250*time.Millisecond)
	defer cancel()

	var wg sync.WaitGroup

	nodeMetrics := make([]Metrics, 0, len(nodes))
	resultsC := make(chan Metrics)

	for _, node := range nodes {
		scrapeURL := fmt.Sprintf("https://%s:%d%s", node.Hostname, nodeExporterPort, metricsPath)
		httpClient := c.nodeExporterHTTPClients.Remote
		if node.CloudInstanceID == c.cloudProvider.GetInstanceID() {
			scrapeURL = fmt.Sprintf("http://127.0.0.1:%d%s", nodeExporterPort, metricsPath)
			httpClient = c.nodeExporterHTTPClients.Local
		}

		wg.Go(func() {
			logErr := func(err error) {
				c.logger.Error("Error collecting node metrics", "cloud_instance_id", node.CloudInstanceID, "err", err)
			}

			reqCtx, reqCancel := context.WithTimeout(ctx, c.cfg.CollectMetricsTimeout)
			defer reqCancel()

			req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, scrapeURL, nil)
			if err != nil {
				logErr(err)
				return
			}

			resp, err := httpClient.Do(req)
			if err != nil {
				logErr(err)
				return
			}
			defer resp.Body.Close() //nolint:errcheck

			if resp.StatusCode != http.StatusOK {
				logErr(fmt.Errorf("unexpected status code %d", resp.StatusCode))
				return
			}

			parser := promexpfmt.NewTextParser(promcommonmodel.LegacyValidation)
			families, err := parser.TextToMetricFamilies(resp.Body)
			if err != nil {
				logErr(err)
				return
			}

			memTotalBytes, ok := gaugeValue(families, "node_memory_MemTotal_bytes")
			if !ok {
				logErr(errors.New("failed to get gauge value node_memory_MemTotal_bytes"))
				return
			}

			memAvailableBytes, ok := gaugeValue(families, "node_memory_MemAvailable_bytes")
			if !ok {
				logErr(errors.New("failed to get gauge value node_memory_MemAvailable_bytes"))
				return
			}

			memoryUsedBytes := memTotalBytes - memAvailableBytes

			load1, load1OK := gaugeValue(families, "node_load1")
			if !load1OK {
				logErr(errors.New("failed to get gauge value node_load1"))
			}
			load5, load5OK := gaugeValue(families, "node_load5")
			if !load5OK {
				logErr(errors.New("failed to get gauge value node_load5"))
			}
			load15, load15OK := gaugeValue(families, "node_load15")
			if !load15OK {
				logErr(errors.New("failed to get gauge value node_load15"))
			}

			cpuTotal, cpuIdle := cpuSeconds(families)
			networkRx, networkTx := networkBytes(families)
			timestamp := scrapeTimestamp(families)

			c.mu.Lock()
			// previous is never pruned of old entries
			prev, ok := c.previous[node.CloudInstanceID]
			c.previous[node.CloudInstanceID] = metricsSample{timestamp, cpuTotal, cpuIdle, networkRx, networkTx}
			c.mu.Unlock()

			metrics := Metrics{
				Node:             node,
				DiskUsage:        diskUsage(families),
				LoadAverage1m:    load1,
				LoadAverage5m:    load5,
				LoadAverage15m:   load15,
				MemoryTotalBytes: uint64(memTotalBytes),
				MemoryUsedBytes:  uint64(memoryUsedBytes),
				Timestamp:        timestamp,
			}

			if ok {
				if elapsed := timestamp.Sub(prev.timestamp).Seconds(); elapsed > 0 {
					if totalDelta := cpuTotal - prev.cpuTotalSecs; totalDelta > 0 {
						metrics.CPUPercent = (totalDelta - (cpuIdle - prev.cpuIdleSecs)) / totalDelta * 100
					}
					metrics.NetworkRxBytesPerSec = (networkRx - prev.networkRxBytes) / elapsed
					metrics.NetworkTxBytesPerSec = (networkTx - prev.networkTxBytes) / elapsed
				}
			}

			resultsC <- metrics
		})
	}

	go func() {
		wg.Wait()
		close(resultsC)
	}()

	for result := range resultsC {
		nodeMetrics = append(nodeMetrics, result)
	}

	return nodeMetrics, nil
}

func gaugeValue(families map[string]*promclientmodel.MetricFamily, name string) (float64, bool) {
	family, ok := families[name]
	if !ok || len(family.GetMetric()) == 0 {
		return 0, false
	}

	return family.GetMetric()[0].GetGauge().GetValue(), true
}

func labelValue(m *promclientmodel.Metric, name string) string {
	for _, l := range m.GetLabel() {
		if l.GetName() == name {
			return l.GetValue()
		}
	}

	return ""
}

func scrapeTimestamp(families map[string]*promclientmodel.MetricFamily) time.Time {
	if v, ok := gaugeValue(families, "node_time_seconds"); ok {
		return time.Unix(0, int64(v*float64(time.Second)))
	}

	return time.Now()
}

func cpuSeconds(families map[string]*promclientmodel.MetricFamily) (total, idle float64) {
	family, ok := families["node_cpu_seconds_total"]
	if !ok {
		return 0, 0
	}

	for _, m := range family.GetMetric() {
		v := m.GetCounter().GetValue()
		total += v

		if labelValue(m, "mode") == "idle" {
			idle += v
		}
	}

	return total, idle
}

func networkBytes(families map[string]*promclientmodel.MetricFamily) (rx, tx float64) {
	if family, ok := families["node_network_receive_bytes_total"]; ok {
		for _, m := range family.GetMetric() {
			if labelValue(m, "device") == "lo" {
				continue
			}

			rx += m.GetCounter().GetValue()
		}
	}

	if family, ok := families["node_network_transmit_bytes_total"]; ok {
		for _, m := range family.GetMetric() {
			if labelValue(m, "device") == "lo" {
				continue
			}

			tx += m.GetCounter().GetValue()
		}
	}

	return rx, tx
}

var pseudoFilesystems = map[string]bool{
	"tmpfs": true, "devtmpfs": true, "overlay": true, "squashfs": true,
	"proc": true, "sysfs": true, "cgroup": true, "cgroup2": true,
	"debugfs": true, "tracefs": true, "devpts": true, "mqueue": true,
	"hugetlbfs": true, "pstore": true, "bpf": true, "autofs": true,
}

func diskUsage(families map[string]*promclientmodel.MetricFamily) []DiskUsage {
	sizeFamily, ok := families["node_filesystem_size_bytes"]
	if !ok {
		return nil
	}

	freeByMount := make(map[string]float64)
	if freeFamily, ok := families["node_filesystem_free_bytes"]; ok {
		for _, m := range freeFamily.GetMetric() {
			freeByMount[labelValue(m, "mountpoint")] = m.GetGauge().GetValue()
		}
	}

	var usages []DiskUsage
	for _, m := range sizeFamily.GetMetric() {
		if pseudoFilesystems[labelValue(m, "fstype")] {
			continue
		}

		mountpoint := labelValue(m, "mountpoint")
		total := m.GetGauge().GetValue()
		usages = append(usages, DiskUsage{
			Path:  mountpoint,
			Total: uint64(total),
			Used:  uint64(total - freeByMount[mountpoint]),
		})
	}

	return usages
}
