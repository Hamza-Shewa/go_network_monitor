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
	GPUPercent          float64
	GPUMemoryUsedBytes  uint64
	GPUMemoryTotalBytes uint64
}

type InterfaceSnapshot struct {
	Name                string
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

type ProbeMetrics struct {
	Target            string
	Latency           time.Duration
	PacketLossPercent float64
	LossAvailable     bool
	SampledAt         time.Time
}

type MetricSample struct {
	Timestamp  time.Time
	Network    NetworkUsage
	System     SystemUsage
	Interfaces []InterfaceSnapshot
	Probe      ProbeMetrics
}
