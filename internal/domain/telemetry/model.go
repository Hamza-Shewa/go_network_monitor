package telemetry

import "time"

type NetworkUsage struct {
	BytesReceivedPerSec float64
	BytesSentPerSec     float64
	TotalBytesReceived  uint64
	TotalBytesSent      uint64
}

type SystemUsage struct {
	CPUPercent          float64
	MemoryUsedBytes     uint64
	MemoryTotalBytes    uint64
	GPUAvailable        bool
	GPUName             string
	GPUPercent          float64
	GPUMemoryUsedBytes  uint64
	GPUMemoryTotalBytes uint64
}

type InterfaceSnapshot struct {
	Name string
	// Counted reports whether this adapter is part of the NetworkUsage totals.
	// Tunnels and virtual switches are not: their traffic also crosses the
	// hardware adapter underneath and would be counted twice.
	Counted             bool
	BytesReceivedPerSec float64
	BytesSentPerSec     float64
	TotalBytesReceived  uint64
	TotalBytesSent      uint64
	PacketsReceived     uint64
	PacketsSent         uint64
	ErrorsReceived      uint64
	ErrorsSent          uint64
	DroppedReceived     uint64
	DroppedSent         uint64
}

// ProbeMetrics describes the connection checks made against Target.
type ProbeMetrics struct {
	Target string
	// Available is false until at least one check has finished.
	Available bool
	// Latency is the most recent successful check, or 0 when the latest failed.
	Latency time.Duration
	// PacketLossPercent is the share of recent checks that failed.
	PacketLossPercent float64
	SampledAt         time.Time
}

type MetricSample struct {
	Timestamp  time.Time
	Network    NetworkUsage
	System     SystemUsage
	Interfaces []InterfaceSnapshot
	Probe      ProbeMetrics
}
