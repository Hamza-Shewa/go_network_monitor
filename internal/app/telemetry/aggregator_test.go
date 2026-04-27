package telemetry

import (
	"testing"
	"time"

	"usage_monitor/internal/domain/telemetry"
)

func TestBuildStateHealthy(t *testing.T) {
	now := time.Date(2026, 4, 27, 12, 0, 0, 0, time.UTC)
	sample := telemetry.MetricSample{
		Timestamp: now,
		System: telemetry.SystemUsage{
			CPUPercent:       20,
			MemoryUsedBytes:  2 * 1024 * 1024 * 1024,
			MemoryTotalBytes: 8 * 1024 * 1024 * 1024,
		},
		Network: telemetry.NetworkUsage{
			BytesReceivedPerSec: 1000,
			BytesSentPerSec:     500,
			TotalBytesReceived:  10,
			TotalBytesSent:      5,
		},
		Probe: telemetry.ProbeMetrics{
			Latency:           100 * time.Millisecond,
			PacketLossPercent: 0,
			LossAvailable:     true,
		},
	}

	state := BuildState(sample, now, DefaultThresholds())

	if state.Status != HealthHealthy {
		t.Fatalf("status = %s, want healthy", state.Status)
	}
	if state.MemoryPercent != 25 {
		t.Fatalf("memory percent = %v, want 25", state.MemoryPercent)
	}
}

func TestBuildStateWarning(t *testing.T) {
	now := time.Date(2026, 4, 27, 12, 0, 0, 0, time.UTC)
	sample := telemetry.MetricSample{
		Timestamp: now,
		System: telemetry.SystemUsage{
			CPUPercent:       95,
			MemoryUsedBytes:  7 * 1024 * 1024 * 1024,
			MemoryTotalBytes: 8 * 1024 * 1024 * 1024,
		},
		Probe: telemetry.ProbeMetrics{
			Latency:           400 * time.Millisecond,
			PacketLossPercent: 9,
			LossAvailable:     true,
		},
	}

	state := BuildState(sample, now, DefaultThresholds())

	if state.Status != HealthWarning {
		t.Fatalf("status = %s, want warning", state.Status)
	}
	if len(state.Reasons) == 0 {
		t.Fatal("expected reasons for warning state")
	}
}

func TestBuildStateDegradedWhenStale(t *testing.T) {
	now := time.Date(2026, 4, 27, 12, 0, 10, 0, time.UTC)
	sample := telemetry.MetricSample{
		Timestamp: now.Add(-30 * time.Second),
	}

	state := BuildState(sample, now, DefaultThresholds())

	if state.Status != HealthDegraded {
		t.Fatalf("status = %s, want degraded", state.Status)
	}
}

func TestAggregatorSmoothsRepeatedSamples(t *testing.T) {
	aggregator := NewAggregator(DefaultThresholds())
	base := time.Date(2026, 4, 27, 12, 0, 0, 0, time.UTC)
	first := telemetry.MetricSample{Timestamp: base, System: telemetry.SystemUsage{CPUPercent: 10, MemoryUsedBytes: 1, MemoryTotalBytes: 10}}
	second := telemetry.MetricSample{Timestamp: base.Add(time.Second), System: telemetry.SystemUsage{CPUPercent: 20, MemoryUsedBytes: 2, MemoryTotalBytes: 10}}
	third := telemetry.MetricSample{Timestamp: base.Add(2 * time.Second), System: telemetry.SystemUsage{CPUPercent: 40, MemoryUsedBytes: 3, MemoryTotalBytes: 10}}

	aggregator.Build(first, base)
	aggregator.Build(second, base.Add(time.Second))
	state := aggregator.Build(third, base.Add(2*time.Second))

	if state.CPUPercent != 23.333333333333332 {
		t.Fatalf("CPUPercent = %v, want smoothed average", state.CPUPercent)
	}
}
