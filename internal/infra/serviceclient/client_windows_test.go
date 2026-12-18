package serviceclient

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"

	"usage_monitor/internal/interfaces/pipeapi"
)

// serve runs handler on a pipe of its own. The real access rules let only the
// system and administrators run a server, so tests use the default ones; package
// pipeapi tests the real ones.
func serve(t *testing.T, handler http.HandlerFunc) (pipe string) {
	t.Helper()
	pipe = fmt.Sprintf(`\\.\pipe\usage_monitor_test_%d_%d`, os.Getpid(), time.Now().UnixNano())
	listener, err := winio.ListenPipe(pipe, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- pipeapi.Serve(ctx, listener, handler) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	return pipe
}

func TestRoundTrip(t *testing.T) {
	pipe := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/alerts" && r.URL.RawQuery == "after=4&limit=9" {
			fmt.Fprint(w, `[{"id":5,"app":{"id":"a","name":"A"},"time":1}]`)
			return
		}
		fmt.Fprint(w, `{"version":1,"problem":"p"}`)
	})
	client := New(pipe)

	status, err := client.Status(t.Context())
	if err != nil || status.Version != 1 || status.Problem != "p" {
		t.Fatalf("Status = %+v, %v", status, err)
	}
	alerts, err := client.Alerts(t.Context(), 4, 9)
	if err != nil || len(alerts) != 1 || alerts[0].ID != 5 || alerts[0].App.Name != "A" {
		t.Fatalf("Alerts = %+v, %v", alerts, err)
	}
}

func TestErrorsAreClear(t *testing.T) {
	pipe := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/explained":
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":"from must be before to"}`)
		case "/v1/broken":
			w.WriteHeader(500)
		default:
			fmt.Fprint(w, "not json")
		}
	})
	client := New(pipe)
	for path, want := range map[string]string{
		"/v1/explained": "from must be before to",
		"/v1/broken":    "500",
		"/v1/garbage":   "not valid JSON",
		"/other":        "unknown request",
	} {
		if _, err := client.Get(t.Context(), path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Get(%s) = %v, want %q", path, err, want)
		}
	}
}

func TestMissingServiceIsRecognised(t *testing.T) {
	if _, err := New(`\\.\pipe\usage_monitor_test_missing`).Status(t.Context()); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("err = %v, want ErrNotRunning", err)
	}
}

func TestServerStopsWithAnIdleClientConnected(t *testing.T) {
	pipe := fmt.Sprintf(`\\.\pipe\usage_monitor_test_idle_%d`, os.Getpid())
	listener, err := winio.ListenPipe(pipe, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- pipeapi.Serve(ctx, listener, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "{}") }))
	}()
	var silent net.Conn
	if silent, err = winio.DialPipeAccess(ctx, pipe, pipeRights); err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	if _, err := New(pipe).Status(ctx); err != nil {
		t.Fatal(err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the server did not stop")
	}
}
