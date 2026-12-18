package etw

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"usage_monitor/internal/domain/traffic"
)

// fakeSession delivers events from a channel until it is closed.
type fakeSession struct {
	events  chan event
	fail    chan error // ends Process with this result
	closed  chan struct{}
	onClose func(deliver func(event))

	deliver func(event)
	closes  int
}

func newFakeSession() *fakeSession {
	return &fakeSession{events: make(chan event), fail: make(chan error, 1), closed: make(chan struct{})}
}

func (f *fakeSession) Process(handle func(event)) error {
	f.deliver = handle
	for {
		select {
		case e := <-f.events:
			handle(e)
		case err := <-f.fail:
			return err
		case <-f.closed:
			return nil
		}
	}
}

func (f *fakeSession) Close() error {
	f.closes++
	if f.onClose != nil {
		f.onClose(f.deliver)
		return nil
	}
	close(f.closed)
	return nil
}

// recorder implements ProcessObserver.
type recorder struct {
	mu    sync.Mutex
	calls []string
}

func (r *recorder) add(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, fmt.Sprintf(format, args...))
}

func (r *recorder) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

func (r *recorder) Started(id uint32, path string) { r.add("started %d %s", id, path) }
func (r *recorder) Exited(id uint32)               { r.add("exited %d", id) }
func (r *recorder) Reset()                         { r.add("reset") }

func sourceWith(s session, processes ProcessObserver) *Source {
	return &Source{processes: processes, stopTimeout: 20 * time.Millisecond, open: func() (session, error) { return s, nil }}
}

func start(ctx context.Context, s *Source, handle func(traffic.Flow)) <-chan error {
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, handle) }()
	return done
}

func wait(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return")
		return nil
	}
}

func TestRunDeliversEventsUntilCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	trace, processes := newFakeSession(), &recorder{}
	var flows []traffic.Flow
	done := start(ctx, sourceWith(trace, processes), func(f traffic.Flow) { flows = append(flows, f) })

	packet := networkEvent(7, 100, "1.1.1.1", "10.0.0.2")
	trace.events <- event{process: true, id: 1, version: 3, data: startEvent(3, 7, 1, `\Device\X\a.exe`)}
	trace.events <- event{id: 10, data: packet}
	trace.events <- event{id: 11, data: packet}
	trace.events <- event{id: 10, data: packet[:5]}
	// The ID of a "connection" event must not be read as a process event, and
	// the other way round.
	trace.events <- event{id: 1, data: startEvent(3, 8, 1, `\Device\X\b.exe`)}
	trace.events <- event{process: true, id: 10, data: packet}
	trace.events <- event{process: true, id: 1, version: 3, data: startEvent(3, 9, 1, `\Device\X\c.exe`)[:20]}
	trace.events <- event{process: true, id: 2, version: 2, data: []byte{7, 0, 0, 0}}
	trace.events <- event{process: true, id: 2, data: []byte{7}}
	cancel()

	if err := wait(t, done); err != nil {
		t.Fatalf("Run = %v, want nil after cancelling", err)
	}
	if trace.closes != 1 {
		t.Fatalf("session closed %d times, want once", trace.closes)
	}
	wantFlows := []traffic.Flow{
		{ProcessID: 7, Bytes: traffic.Bytes{Sent: 100}},
		{ProcessID: 7, Bytes: traffic.Bytes{Received: 100}},
	}
	if !slices.Equal(flows, wantFlows) {
		t.Errorf("flows = %+v, want %+v", flows, wantFlows)
	}
	// Process 9 is reported without a name, so that a reused ID is not mixed up.
	wantCalls := []string{"reset", `started 7 \Device\X\a.exe`, "started 9 ", "exited 7"}
	if got := processes.list(); !slices.Equal(got, wantCalls) {
		t.Errorf("processes = %q, want %q", got, wantCalls)
	}
}

func TestNothingIsDeliveredAfterRunReturned(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	trace, processes := newFakeSession(), &recorder{}
	late := func(deliver func(event)) {
		deliver(event{id: 10, data: networkEvent(7, 100, "1.1.1.1", "10.0.0.2")})
		deliver(event{process: true, id: 2, data: []byte{7, 0, 0, 0}})
	}
	// This session never ends, and flushes its buffers while closing.
	trace.onClose = late
	flows := 0
	done := start(ctx, sourceWith(trace, processes), func(traffic.Flow) { flows++ })
	trace.events <- event{id: 12}
	cancel()

	if err := wait(t, done); err != nil {
		t.Fatalf("Run = %v, want nil even when the session hangs", err)
	}
	late(trace.deliver)
	if flows != 0 || len(processes.list()) != 1 {
		t.Fatalf("got %d flows and %q after cancelling", flows, processes.list())
	}
}

func TestRunReportsAnEarlyEnd(t *testing.T) {
	broken := errors.New("broken")
	for _, result := range []error{nil, broken} {
		t.Run(fmt.Sprint(result), func(t *testing.T) {
			trace := newFakeSession()
			trace.fail <- result
			err := wait(t, start(t.Context(), sourceWith(trace, &recorder{}), func(traffic.Flow) {}))
			if err == nil || strings.Contains(err.Error(), "%!") || result != nil && !errors.Is(err, result) {
				t.Fatalf("Run = %v, want an error about %v", err, result)
			}
			if trace.closes != 1 {
				t.Fatalf("session closed %d times, want once", trace.closes)
			}
		})
	}
}

func TestRunDoesNotTraceWhenAlreadyCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s := &Source{processes: &recorder{}, open: func() (session, error) {
		t.Error("opened a session")
		return nil, errors.New("unexpected")
	}}
	if err := s.Run(ctx, nil); err != nil {
		t.Fatal(err)
	}
}

func TestStopDoesNotWaitForAStuckHandler(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	trace := newFakeSession()
	stuck, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	done := start(ctx, sourceWith(trace, &recorder{}), func(traffic.Flow) { close(stuck); <-release })
	trace.events <- event{id: 10, data: networkEvent(7, 100, "1.1.1.1", "10.0.0.2")}
	<-stuck
	cancel()
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
}

func TestStopDoesNotWaitForAStuckClose(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	trace, release := newFakeSession(), make(chan struct{})
	defer close(release)
	trace.onClose = func(func(event)) { <-release }
	done := start(ctx, sourceWith(trace, &recorder{}), func(traffic.Flow) {})
	trace.events <- event{id: 12}
	cancel()
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
}
