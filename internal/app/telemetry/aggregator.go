package telemetry

import (
	"time"

	"usage_monitor/internal/domain/telemetry"
)

type Aggregator struct {
	thresholds Thresholds
	window     []State
	windowSize int
}

func NewAggregator(thresholds Thresholds) *Aggregator {
	if thresholds == (Thresholds{}) {
		thresholds = DefaultThresholds()
	}

	return &Aggregator{thresholds: thresholds, windowSize: 3}
}

func (a *Aggregator) Build(sample telemetry.MetricSample, now time.Time) State {
	if a == nil {
		return BuildState(sample, now, DefaultThresholds())
	}

	state := BuildState(sample, now, a.thresholds)
	a.window = append(a.window, state)
	if len(a.window) > a.windowSize {
		a.window = a.window[len(a.window)-a.windowSize:]
	}

	if len(a.window) == 1 {
		return state
	}

	return smoothState(a.window, state)
}

func smoothState(window []State, latest State) State {
	var totalCPU float64
	var totalMemoryPercent float64
	var totalNetworkIn float64
	var totalNetworkOut float64
	var totalLatency time.Duration
	var totalPacketLoss float64

	for _, item := range window {
		totalCPU += item.CPUPercent
		totalMemoryPercent += item.MemoryPercent
		totalNetworkIn += item.NetworkInBytesPerSec
		totalNetworkOut += item.NetworkOutBytesPerSec
		totalLatency += item.Latency
		totalPacketLoss += item.PacketLossPercent
	}

	count := float64(len(window))
	latest.CPUPercent = totalCPU / count
	latest.MemoryPercent = totalMemoryPercent / count
	latest.NetworkInBytesPerSec = totalNetworkIn / count
	latest.NetworkOutBytesPerSec = totalNetworkOut / count
	latest.Latency = time.Duration(int64(totalLatency) / int64(len(window)))
	latest.PacketLossPercent = totalPacketLoss / count

	return latest
}
