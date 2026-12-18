package pipeapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"usage_monitor/internal/domain/traffic"
)

func TestConnectionsAreLimited(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener := limit(inner, 2)
	accepted := make(chan net.Conn)
	ended := make(chan error, 1)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				ended <- err
				return
			}
			accepted <- conn
		}
	}()
	for range 3 {
		conn, err := net.Dial("tcp", inner.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
	}
	first, second := <-accepted, <-accepted
	select {
	case <-accepted:
		t.Fatal("a third connection was accepted")
	case <-time.After(100 * time.Millisecond):
	}
	first.Close()
	first.Close() // counts once
	third := <-accepted
	if len(listener.(*limitListener).open) != 2 {
		t.Fatal("closing twice freed two places")
	}

	// The listener is full and must still close.
	listener.Close()
	select {
	case err := <-ended:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("Accept = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Accept did not end")
	}
	second.Close()
	third.Close()
}

// slowQueries counts how many questions run at once.
type slowQueries struct {
	fakeQueries
	running, most atomic.Int32
}

func (s *slowQueries) UsageByApp(ctx context.Context, _, _ time.Time) ([]traffic.Usage, error) {
	s.most.Store(max(s.most.Load(), s.running.Add(1)))
	defer s.running.Add(-1)
	time.Sleep(time.Second)
	return nil, nil
}

func TestHistoryQueriesAreLimited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := &slowQueries{}
		handler := NewHandler(q)
		ask := func(ctx context.Context, path string) int {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))
			return w.Code
		}
		answers := make(chan int, 20)
		for range 20 {
			go func() { answers <- ask(t.Context(), "/v1/apps?from=1&to=2") }()
		}
		synctest.Wait()

		// Questions about the present do not wait, and neither does a caller who
		// gave up.
		started := time.Now()
		gone, cancel := context.WithCancel(t.Context())
		cancel()
		if code := ask(t.Context(), "/v1/live"); code != http.StatusOK || ask(gone, "/v1/apps?from=1&to=2") == http.StatusOK {
			t.Errorf("live = %d", code)
		}
		if time.Since(started) != 0 {
			t.Errorf("waited %s", time.Since(started))
		}
		for range 20 {
			if code := <-answers; code != http.StatusOK {
				t.Errorf("answer = %d", code)
			}
		}
		if most := q.most.Load(); most != maxQueries {
			t.Errorf("%d queries at once, want %d", most, maxQueries)
		}
	})
}
