package telemetry

import (
	"time"

	"usage_monitor/internal/domain/telemetry"
)

type HealthStatus string

const (
	HealthHealthy  HealthStatus = "healthy"
	HealthWarning  HealthStatus = "warning"
	HealthDegraded HealthStatus = "degraded"
)

type Thresholds struct {
	MaxCPUPercent        float64
	MaxMemoryPercent     float64
	MaxPacketLossPercent float64
	MaxLatency           time.Duration
	StaleAfter           time.Duration
}

func DefaultThresholds() Thresholds {
	return Thresholds{
		MaxCPUPercent:        85,
		MaxMemoryPercent:     85,
		MaxPacketLossPercent: 5,
		MaxLatency:           250 * time.Millisecond,
		StaleAfter:           10 * time.Second,
	}
}

type State struct {
	Timestamp             time.Time
	CPUPercent            float64
	MemoryPercent         float64
	MemoryUsedBytes       uint64
	MemoryTotalBytes      uint64
	GPUPercent            float64
	GPUMemoryPercent      float64
	GPUMemoryUsedBytes    uint64
	GPUMemoryTotalBytes   uint64
	NetworkInBytesPerSec  float64
	NetworkOutBytesPerSec float64
	TotalBytesReceived    uint64
	TotalBytesSent        uint64
	Latency               time.Duration
	PacketLossPercent     float64
	ProbeAvailable        bool
	Status                HealthStatus
	Reasons               []string
}

func BuildState(sample telemetry.MetricSample, now time.Time, thresholds Thresholds) State {
	state := State{
		Timestamp:             sample.Timestamp,
		CPUPercent:            sample.System.CPUPercent,
		MemoryUsedBytes:       sample.System.MemoryUsedBytes,
		MemoryTotalBytes:      sample.System.MemoryTotalBytes,
		GPUPercent:            sample.System.GPUPercent,
		GPUMemoryUsedBytes:    sample.System.GPUMemoryUsedBytes,
		GPUMemoryTotalBytes:   sample.System.GPUMemoryTotalBytes,
		NetworkInBytesPerSec:  sample.Network.BytesReceivedPerSec,
		NetworkOutBytesPerSec: sample.Network.BytesSentPerSec,
		TotalBytesReceived:    sample.Network.TotalBytesReceived,
		TotalBytesSent:        sample.Network.TotalBytesSent,
		Latency:               sample.Probe.Latency,
		PacketLossPercent:     sample.Probe.PacketLossPercent,
		ProbeAvailable:        sample.Probe.LossAvailable || sample.Probe.Latency > 0,
		Status:                HealthHealthy,
	}

	if sample.System.MemoryTotalBytes > 0 {
		state.MemoryPercent = float64(sample.System.MemoryUsedBytes) / float64(sample.System.MemoryTotalBytes) * 100
	}
	if sample.System.GPUMemoryTotalBytes > 0 {
		state.GPUMemoryPercent = float64(sample.System.GPUMemoryUsedBytes) / float64(sample.System.GPUMemoryTotalBytes) * 100
	}

	if thresholds.StaleAfter > 0 && now.Sub(sample.Timestamp) > thresholds.StaleAfter {
		state.Status = HealthDegraded
		state.Reasons = append(state.Reasons, "stale sample")
		return state
	}

	if thresholds.MaxCPUPercent > 0 && sample.System.CPUPercent >= thresholds.MaxCPUPercent {
		state.Status = HealthWarning
		state.Reasons = append(state.Reasons, "cpu threshold exceeded")
	}
	if thresholds.MaxMemoryPercent > 0 && state.MemoryPercent >= thresholds.MaxMemoryPercent {
		state.Status = HealthWarning
		state.Reasons = append(state.Reasons, "memory threshold exceeded")
	}
	if thresholds.MaxLatency > 0 && sample.Probe.Latency > thresholds.MaxLatency {
		state.Status = HealthWarning
		state.Reasons = append(state.Reasons, "latency threshold exceeded")
	}
	if thresholds.MaxPacketLossPercent > 0 && sample.Probe.PacketLossPercent >= thresholds.MaxPacketLossPercent {
		state.Status = HealthWarning
		state.Reasons = append(state.Reasons, "packet loss threshold exceeded")
	}

	return state
}
