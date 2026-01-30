package agent

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
	gopsnet "github.com/shirou/gopsutil/v4/net"
)

// NodeInfo holds information about the node.
type NodeInfo struct {
	Hostname        string
	PrivateIPv4     string
	CloudProvider   string
	CloudInstanceID string
	CloudRegion     string
}

// DiskUsage holds disk usage data.
type DiskUsage struct {
	Path  string
	Total uint64
	Used  uint64
}

// Metrics holds system metrics.
type Metrics struct {
	Timestamp        time.Time
	CPUPercent       float64
	MemoryUsedBytes  uint64
	MemoryTotalBytes uint64
	DiskUsage        []DiskUsage
	LoadAverage1m    float64
	LoadAverage5m    float64
	LoadAverage15m   float64
	NetworkBytesSent uint64
	NetworkBytesRecv uint64
	CustomMetrics    map[string]any
}

// MetricsPayload wraps all metrics data for transport.
type MetricsPayload struct {
	StackID      string
	AgentVersion string
	Metrics      []Metrics
}

// MetricsCollector collects node info and metrics.
type MetricsCollector interface {
	CollectNodeInfo(ctx context.Context) (NodeInfo, error)
	CollectMetrics(ctx context.Context) (Metrics, error)
}

// Collector collects metrics.
type Collector struct {
	cloudInfoProvider CloudInfoProvider
	httpClient        *http.Client
}

// NewCollector returns a new Collector.
func NewCollector(cloudInfoProvider CloudInfoProvider) *Collector {
	return &Collector{
		cloudInfoProvider: cloudInfoProvider,
		httpClient: &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{
				// TODO: verify TLS
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // See TODO above
			},
		},
	}
}

// CollectNodeInfo collects node info.
func (c *Collector) CollectNodeInfo(context.Context) (NodeInfo, error) {
	hostname, err := os.Hostname()
	if err != nil {
		return NodeInfo{}, err
	}

	return NodeInfo{
		Hostname:        hostname,
		PrivateIPv4:     c.getPrivateIP(),
		CloudProvider:   c.cloudInfoProvider.Name(),
		CloudInstanceID: c.cloudInfoProvider.GetInstanceID(),
		CloudRegion:     c.cloudInfoProvider.GetRegion(),
	}, nil
}

// CollectMetrics collects metrics.
func (c *Collector) CollectMetrics(_ context.Context) (Metrics, error) {
	m := Metrics{
		Timestamp: time.Now().UTC(),
	}

	cpuPercent, err := cpu.Percent(0, false)
	if err == nil && len(cpuPercent) > 0 {
		m.CPUPercent = cpuPercent[0]
	}

	memInfo, err := mem.VirtualMemory()
	if err == nil {
		m.MemoryUsedBytes = memInfo.Used
		m.MemoryTotalBytes = memInfo.Total
	}

	partitions, err := disk.Partitions(false)
	if err == nil {
		for _, p := range partitions {
			usage, err := disk.Usage(p.Mountpoint)
			if err != nil {
				continue
			}
			m.DiskUsage = append(m.DiskUsage, DiskUsage{
				Path:  p.Mountpoint,
				Total: usage.Total,
				Used:  usage.Used,
			})
		}
	}

	loadAvg, err := load.Avg()
	if err == nil {
		m.LoadAverage1m = loadAvg.Load1
		m.LoadAverage5m = loadAvg.Load5
		m.LoadAverage15m = loadAvg.Load15
	}

	netIO, err := gopsnet.IOCounters(false)
	if err == nil && len(netIO) > 0 {
		m.NetworkBytesSent = netIO[0].BytesSent
		m.NetworkBytesRecv = netIO[0].BytesRecv
	}

	// OpenBao-specific:
	req, err := http.NewRequest("GET", "https://localhost:8200/v1/sys/health", nil)
	if err != nil {
		return Metrics{}, fmt.Errorf("new request: %w", err)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return Metrics{}, fmt.Errorf("fetch sys/health: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return Metrics{}, fmt.Errorf("read body: %w", err)
	}
	m.CustomMetrics = map[string]any{"health": json.RawMessage(body)}

	return m, nil
}

func (c *Collector) getPrivateIP() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}

	for _, addr := range addrs {
		if ipNet, ok := addr.(*net.IPNet); ok && !ipNet.IP.IsLoopback() {
			if ipNet.IP.To4() != nil && isPrivateIP(ipNet.IP) {
				return ipNet.IP.String()
			}
		}
	}

	return ""
}

func isPrivateIP(ip net.IP) bool {
	privateRanges := []string{
		"10.0.0.0/8",
		"172.16.0.0/12",
		"192.168.0.0/16",
	}

	for _, cidr := range privateRanges {
		_, network, _ := net.ParseCIDR(cidr)
		if network.Contains(ip) {
			return true
		}
	}
	return false
}
