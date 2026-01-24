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

	"github.com/carlmjohnson/requests"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
	gopsnet "github.com/shirou/gopsutil/v4/net"
)

// NodeInfo holds information about the node.
type NodeInfo struct {
	Hostname        string `json:"hostname"`
	PrivateIPv4     string `json:"private_ipv4"`
	CloudProvider   string `json:"cloud_provider"`
	CloudInstanceID string `json:"cloud_instance_id"`
	CloudRegion     string `json:"cloud_region"`
}

// DiskUsage holds disk usage data.
type DiskUsage struct {
	Path        string  `json:"path"`
	Total       uint64  `json:"total"`
	Used        uint64  `json:"used"`
	UsedPercent float64 `json:"used_percent"`
}

// Metrics holds system metrics.
type Metrics struct {
	Timestamp        time.Time      `json:"timestamp"`
	CPUPercent       float64        `json:"cpu_percent"`
	MemoryUsedBytes  uint64         `json:"memory_used_bytes"`
	MemoryTotalBytes uint64         `json:"memory_total_bytes"`
	DiskUsage        []DiskUsage    `json:"disk_usage"`
	LoadAverage1m    float64        `json:"load_average_1m"`
	LoadAverage5m    float64        `json:"load_average_5m"`
	LoadAverage15m   float64        `json:"load_average_15m"`
	NetworkBytesSent uint64         `json:"network_bytes_sent"`
	NetworkBytesRecv uint64         `json:"network_bytes_recv"`
	CustomMetrics    map[string]any `json:"custom_metrics"`
}

// MetricsPayload wraps all metrics data for transport.
type MetricsPayload struct {
	StackID      string    `json:"stack_id"`
	AgentVersion string    `json:"agent_version"`
	Node         NodeInfo  `json:"node"`
	Metrics      []Metrics `json:"metrics"`
}

// MetricsCollector collects node info and metrics.
type MetricsCollector interface {
	CollectNodeInfo(ctx context.Context) (NodeInfo, error)
	CollectMetrics(ctx context.Context) (Metrics, error)
}

// Collector collects metrics.
type Collector struct {
	cloudProvider string
	cloudRegion   string
	httpClient    *http.Client
}

// NewCollector returns a new Collector.
func NewCollector(cloudProvider, cloudRegion string) *Collector {
	return &Collector{
		cloudProvider: cloudProvider,
		cloudRegion:   cloudRegion,
		httpClient: &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{
				// TODO: verify TLS
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
			},
		},
	}
}

// CollectNodeInfo collects node info.
func (c *Collector) CollectNodeInfo(ctx context.Context) (NodeInfo, error) {
	hostname, err := os.Hostname()
	if err != nil {
		return NodeInfo{}, err
	}

	privateIP := c.getPrivateIP()

	// AWS-specific instance ID
	var token string
	err = requests.
		URL("http://169.254.169.254/latest/api/token").
		Method("PUT").
		Header("x-aws-ec2-metadata-token-ttl-seconds", "60").
		ToString(&token).
		Fetch(ctx)
	if err != nil {
		return NodeInfo{}, fmt.Errorf("fetch metadata token: %w", err)
	}

	var instanceID string
	err = requests.
		URL("http://169.254.169.254/latest/meta-data/instance-id").
		Method("GET").
		Header("x-aws-ec2-metadata-token", token).
		ToString(&instanceID).
		Fetch(ctx)
	if err != nil {
		return NodeInfo{}, fmt.Errorf("fetch instance ID: %w", err)
	}

	return NodeInfo{
		Hostname:        hostname,
		PrivateIPv4:     privateIP,
		CloudProvider:   c.cloudProvider,
		CloudInstanceID: instanceID,
		CloudRegion:     c.cloudRegion,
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
				Path:        p.Mountpoint,
				Total:       usage.Total,
				Used:        usage.Used,
				UsedPercent: usage.UsedPercent,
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
