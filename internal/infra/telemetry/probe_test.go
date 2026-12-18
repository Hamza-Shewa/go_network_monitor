package telemetry

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func testProber(t *testing.T, dial dialFunc) *Prober {
	t.Helper()
	p, err := NewProber("192.0.2.1:443")
	if err != nil {
		t.Fatal(err)
	}
	p.dial = dial
	return p
}

func TestDeadConnectionNeverBlocksLatest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := testProber(t, func(ctx context.Context, _ string) error {
			<-ctx.Done()
			return ctx.Err()
		})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { p.Run(ctx); close(done) }()

		start := time.Now()
		if p.Latest().Available {
			t.Fatal("no check has finished yet")
		}
		if waited := time.Since(start); waited != 0 {
			t.Fatalf("Latest waited %s", waited)
		}

		time.Sleep(5500 * time.Millisecond)
		got := p.Latest()
		if !got.Available || got.PacketLossPercent != 100 || got.Latency != 0 {
			t.Fatalf("got %+v, want 100%% loss and no latency", got)
		}
		cancel()
		<-done
	})
}

func TestProberMeasuresLatencyAndLoss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		p := testProber(t, func(context.Context, string) error {
			time.Sleep(20 * time.Millisecond)
			calls++
			if calls == 2 {
				return errors.New("refused")
			}
			return nil
		})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { p.Run(ctx); close(done) }()

		time.Sleep(3500 * time.Millisecond) // checks at 0s, 1s, 2s and 3s
		got := p.Latest()
		if got.PacketLossPercent != 25 || got.Latency != 20*time.Millisecond {
			t.Fatalf("got %+v, want 25%% loss and 20ms", got)
		}
		cancel()
		<-done
	})
}

func TestLateResultDoesNotReplaceNewerOne(t *testing.T) {
	p := testProber(t, nil)
	base := time.Now()
	p.record(base.Add(time.Second), 10*time.Millisecond, true)
	p.record(base, 1900*time.Millisecond, true)
	if got := p.Latest().Latency; got != 10*time.Millisecond {
		t.Fatalf("Latency = %s, want the newer 10ms", got)
	}
}

func TestLossForgetsOldFailures(t *testing.T) {
	p := testProber(t, nil)
	now := time.Now()
	p.record(now, 0, false)
	for i := range probeWindow {
		p.record(now.Add(time.Duration(i+1)*time.Second), time.Millisecond, true)
	}
	if got := p.Latest().PacketLossPercent; got != 0 {
		t.Fatalf("loss = %v, want 0", got)
	}
}

func TestNewProberRejectsBadTargets(t *testing.T) {
	for _, target := range []string{"", "1.1.1.1", ":443", "1.1.1.1:nope"} {
		if _, err := NewProber(target); err == nil {
			t.Errorf("NewProber(%q) accepted a bad target", target)
		}
	}
}
