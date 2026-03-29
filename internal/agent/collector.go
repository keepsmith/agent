package agent

import (
	"context"
	"fmt"
	"net"
	"os"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
	gopsnet "github.com/shirou/gopsutil/v4/net"
)

// CloudInfoProvider returns information about a cloud provider.
type CloudInfoProvider interface {
	Name() string
	GetInstanceID() string
	GetRegion() string
}

// NodeInfo holds information about the node.
type NodeInfo struct {
	Hostname    string
	PrivateIPv4 string
}

// DiskUsage holds disk usage data.
type DiskUsage struct {
	Path  string
	Total uint64
	Used  uint64
}

// Metrics holds system metrics.
type Metrics struct {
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
	CustomMetrics        map[string]any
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

type netIOSnapshot struct {
	bytesSent uint64
	bytesRecv uint64
	at        time.Time
}

// Collector collects metrics.
type Collector struct {
	cloudInfoProvider CloudInfoProvider
	metricsGetter     MetricsGetter
	prevNetIO         *netIOSnapshot
}

// MetricsGetter gets metrics, probably for some specific stack.
type MetricsGetter interface {
	GetMetrics(ctx context.Context) (map[string]any, error)
}

// NewCollector returns a new Collector.
func NewCollector(cloudInfoProvider CloudInfoProvider, metricsGetter MetricsGetter) *Collector {
	return &Collector{
		cloudInfoProvider: cloudInfoProvider,
		metricsGetter:     metricsGetter,
	}
}

// CollectNodeInfo collects node info.
func (c *Collector) CollectNodeInfo(context.Context) (NodeInfo, error) {
	hostname, err := os.Hostname()
	if err != nil {
		return NodeInfo{}, err
	}

	return NodeInfo{
		Hostname:    hostname,
		PrivateIPv4: c.getPrivateIP(),
	}, nil
}

// CollectMetrics collects metrics.
func (c *Collector) CollectMetrics(ctx context.Context) (Metrics, error) {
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
		now := time.Now()
		cur := netIO[0]
		if c.prevNetIO != nil {
			elapsed := now.Sub(c.prevNetIO.at).Seconds()
			if elapsed > 0 {
				m.NetworkTxBytesPerSec = float64(cur.BytesSent-c.prevNetIO.bytesSent) / elapsed
				m.NetworkRxBytesPerSec = float64(cur.BytesRecv-c.prevNetIO.bytesRecv) / elapsed
			}
		}
		c.prevNetIO = &netIOSnapshot{bytesSent: cur.BytesSent, bytesRecv: cur.BytesRecv, at: now}
	}

	customMetrics, err := c.metricsGetter.GetMetrics(ctx)
	if err != nil {
		return Metrics{}, fmt.Errorf("get metrics: %w", err)
	}
	m.CustomMetrics = customMetrics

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
