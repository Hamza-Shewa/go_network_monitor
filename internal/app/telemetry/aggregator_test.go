package telemetry

import (
	"errors"
	"slices"
	"strings"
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
			Available:         true,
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
			Available:         true,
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

func TestAggregatorIgnoresFailedProbesInLatency(t *testing.T) {
	aggregator := NewAggregator(DefaultThresholds())
	base := time.Date(2026, 4, 27, 12, 0, 0, 0, time.UTC)
	answered := telemetry.MetricSample{Timestamp: base, Probe: telemetry.ProbeMetrics{Latency: 100 * time.Millisecond}}
	failed := telemetry.MetricSample{Timestamp: base.Add(time.Second)}

	aggregator.Build(answered, base)
	state := aggregator.Build(failed, base.Add(time.Second))

	if state.Latency != 100*time.Millisecond {
		t.Fatalf("Latency = %s, want 100ms: a failed probe is not a 0ms reply", state.Latency)
	}
}

func TestCurrentGoesStaleWithoutNewSamples(t *testing.T) {
	aggregator := NewAggregator(DefaultThresholds())
	base := time.Date(2026, 4, 27, 12, 0, 0, 0, time.UTC)
	aggregator.Build(telemetry.MetricSample{Timestamp: base}, base)

	if state, ok := aggregator.Current(base.Add(10 * time.Second)); !ok || state.Status != HealthHealthy {
		t.Fatalf("at 10s: ok=%v status=%s, want healthy", ok, state.Status)
	}
	state, _ := aggregator.Current(base.Add(11 * time.Second))
	if state.Status != HealthDegraded || len(state.Reasons) != 1 {
		t.Fatalf("at 11s: status=%s reasons=%v, want degraded with one reason", state.Status, state.Reasons)
	}
}

func TestCurrentReportsCollectionFailureUntilNextSample(t *testing.T) {
	aggregator := NewAggregator(DefaultThresholds())
	base := time.Date(2026, 4, 27, 12, 0, 0, 0, time.UTC)

	if _, ok := aggregator.Current(base); ok {
		t.Fatal("expected nothing to report before the first sample")
	}

	aggregator.Fail(errors.New("access denied"))
	state, ok := aggregator.Current(base)
	if !ok || state.Status != HealthDegraded || len(state.Reasons) != 1 || !strings.Contains(state.Reasons[0], "access denied") {
		t.Fatalf("ok=%v state=%+v, want degraded naming the error", ok, state)
	}

	aggregator.Build(telemetry.MetricSample{Timestamp: base}, base)
	if state, _ := aggregator.Current(base); state.Status != HealthHealthy {
		t.Fatalf("status = %s after a good sample, want healthy", state.Status)
	}
}

func TestLatencyUnavailableWhenAllRecentProbesFailed(t *testing.T) {
	aggregator := NewAggregator(DefaultThresholds())
	now := time.Now()
	state := aggregator.Build(telemetry.MetricSample{Timestamp: now, Probe: telemetry.ProbeMetrics{Available: true, PacketLossPercent: 100}}, now)

	if state.LatencyAvailable || state.Status != HealthWarning {
		t.Fatalf("available=%v status=%s, want no latency and a warning", state.LatencyAvailable, state.Status)
	}
}

func TestSlowPollingIsNotStaleBetweenSamples(t *testing.T) {
	now := time.Now()
	a := NewAggregator(DefaultThresholds().ForPollInterval(30 * time.Second))
	a.Build(telemetry.MetricSample{Timestamp: now}, now)
	for after, stale := range map[time.Duration]bool{31 * time.Second: false, 91 * time.Second: true} {
		state, _ := a.Current(now.Add(after))
		if got := slices.Contains(state.Reasons, staleReason); got != stale {
			t.Errorf("stale after %s = %v, want %v", after, got, stale)
		}
	}
	if got := DefaultThresholds().ForPollInterval(time.Second).StaleAfter; got != 10*time.Second {
		t.Errorf("stale after %s with fast polling, want 10s", got)
	}
}
