package telemetry

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	domaintelemetry "usage_monitor/internal/domain/telemetry"
)

const (
	probeInterval = time.Second
	probeTimeout  = 2 * time.Second
	// probeWindow is how many recent checks the loss figure covers. At 30, one
	// failure is 3.3%, below the default 5% warning.
	probeWindow = 30
)

type dialFunc func(ctx context.Context, address string) error

// Prober checks the connection to a TCP address in the background, so that a
// slow or dead connection never delays the metrics around it.
type Prober struct {
	target   string
	interval time.Duration
	timeout  time.Duration
	dial     dialFunc

	mu     sync.Mutex
	recent []bool
	latest domaintelemetry.ProbeMetrics
}

// NewProber returns a prober for a host:port target.
func NewProber(target string) (*Prober, error) {
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return nil, fmt.Errorf("probe target %q: %w", target, err)
	}
	if host == "" {
		return nil, fmt.Errorf("probe target %q: missing host", target)
	}
	if _, err := net.LookupPort("tcp", port); err != nil {
		return nil, fmt.Errorf("probe target %q: %w", target, err)
	}

	return &Prober{
		target:   target,
		interval: probeInterval,
		timeout:  probeTimeout,
		dial:     dialTCP,
		latest:   domaintelemetry.ProbeMetrics{Target: target},
	}, nil
}

// Run checks the target until ctx is cancelled. Checks overlap when the
// connection is slower than the interval.
func (p *Prober) Run(ctx context.Context) {
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()

	var running sync.WaitGroup
	defer running.Wait()
	for {
		running.Go(func() { p.check(ctx) })
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Latest returns the most recent finished check without waiting for one.
func (p *Prober) Latest() domaintelemetry.ProbeMetrics {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.latest
}

func (p *Prober) check(ctx context.Context) {
	dialCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	start := time.Now()
	err := p.dial(dialCtx, p.target)
	latency := time.Since(start)
	if ctx.Err() != nil {
		return // shutting down, not a failed connection
	}

	p.record(start, latency, err == nil)
}

func (p *Prober) record(start time.Time, latency time.Duration, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.recent = append(p.recent, ok)
	if len(p.recent) > probeWindow {
		p.recent = p.recent[len(p.recent)-probeWindow:]
	}
	failures := 0
	for _, succeeded := range p.recent {
		if !succeeded {
			failures++
		}
	}
	p.latest.Available = true
	p.latest.PacketLossPercent = float64(failures) / float64(len(p.recent)) * 100

	// Overlapping checks can finish out of order; keep the newest result.
	if start.Before(p.latest.SampledAt) {
		return
	}
	p.latest.SampledAt = start
	p.latest.Latency = 0
	if ok {
		p.latest.Latency = max(latency, time.Microsecond)
	}
}

func dialTCP(ctx context.Context, address string) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	return conn.Close()
}
