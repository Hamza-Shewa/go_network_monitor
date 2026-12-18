package telemetry

import (
	"slices"
	"sync"
	"time"

	"usage_monitor/internal/domain/telemetry"
)

// Aggregator turns samples into the state the UI shows. It is safe for
// concurrent use: samples arrive on the collection goroutine while the UI reads
// Current on its own timer.
type Aggregator struct {
	thresholds Thresholds
	windowSize int

	mu      sync.Mutex
	window  []State
	latest  State
	hasData bool
	failure error
}

func NewAggregator(thresholds Thresholds) *Aggregator {
	if thresholds == (Thresholds{}) {
		thresholds = DefaultThresholds()
	}

	return &Aggregator{thresholds: thresholds, windowSize: 3}
}

// Build records a sample and returns the smoothed state.
func (a *Aggregator) Build(sample telemetry.MetricSample, now time.Time) State {
	a.mu.Lock()
	defer a.mu.Unlock()

	state := BuildState(sample, now, a.thresholds)
	a.window = append(a.window, state)
	if len(a.window) > a.windowSize {
		a.window = a.window[len(a.window)-a.windowSize:]
	}

	a.latest = smoothState(a.window, state)
	a.hasData = true
	a.failure = nil
	return a.latest
}

// Fail records that collecting a sample failed. The next Build clears it.
func (a *Aggregator) Fail(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.failure = err
}

// Current returns the latest state as it stands at now: degraded when
// collection is failing or the numbers are too old. ok is false when there is
// nothing to report yet.
func (a *Aggregator) Current(now time.Time) (state State, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !a.hasData && a.failure == nil {
		return State{}, false
	}

	state = a.latest
	state.Reasons = slices.Clone(state.Reasons)
	if a.failure != nil {
		state.Status = HealthDegraded
		state.Reasons = append([]string{"collection failing: " + a.failure.Error()}, state.Reasons...)
	}
	if a.hasData && a.thresholds.StaleAfter > 0 && now.Sub(state.Timestamp) > a.thresholds.StaleAfter {
		state.Status = HealthDegraded
		if !slices.Contains(state.Reasons, staleReason) {
			state.Reasons = append(state.Reasons, staleReason)
		}
	}
	return state, true
}

func smoothState(window []State, latest State) State {
	var totalCPU float64
	var totalMemoryPercent float64
	var totalNetworkIn float64
	var totalNetworkOut float64
	var totalLatency time.Duration
	var latencies int

	for _, item := range window {
		totalCPU += item.CPUPercent
		totalMemoryPercent += item.MemoryPercent
		totalNetworkIn += item.NetworkInBytesPerSec
		totalNetworkOut += item.NetworkOutBytesPerSec
		// A failed probe has no latency. Counting it as 0ms would make a
		// failing connection look faster.
		if item.LatencyAvailable {
			totalLatency += item.Latency
			latencies++
		}
	}

	count := float64(len(window))
	latest.CPUPercent = totalCPU / count
	latest.MemoryPercent = totalMemoryPercent / count
	latest.NetworkInBytesPerSec = totalNetworkIn / count
	latest.NetworkOutBytesPerSec = totalNetworkOut / count
	latest.LatencyAvailable = latencies > 0
	latest.Latency = 0
	if latencies > 0 {
		latest.Latency = totalLatency / time.Duration(latencies)
	}

	return latest
}
