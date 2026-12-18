package etw

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"usage_monitor/internal/domain/traffic"
)

// testSession differs from the real name, so that the test never stops the
// session of an installed service.
const testSession = "usage_monitor_traffic_test"

func TestRunWithoutAdministratorRights(t *testing.T) {
	if windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("this test needs a process without administrator rights")
	}
	err := wait(t, start(t.Context(), NewSource(&recorder{}), func(traffic.Flow) {}))
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) || !strings.Contains(err.Error(), "administrator") {
		t.Fatalf("Run = %v, want a clear access denied error", err)
	}
}

// TestLiveTrace sees the traffic and the child of this very process. It needs
// administrator rights and a network.
func TestLiveTrace(t *testing.T) {
	// Leave a session behind, as a crash would.
	if _, err := openSession(testSession); errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Skip("live tracing was not tested: it needs administrator rights")
	} else if err != nil {
		t.Fatal(err)
	}

	processes := &recorder{}
	s := NewSource(processes)
	s.open = func() (session, error) { return openSession(testSession) }
	var mu sync.Mutex
	var own traffic.Bytes
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := start(ctx, s, func(f traffic.Flow) {
		mu.Lock()
		defer mu.Unlock()
		if f.ProcessID == uint32(os.Getpid()) {
			own = own.Add(f.Bytes)
		}
	})
	// The providers are switched on in the background.
	time.Sleep(time.Second)

	if err := exec.Command(os.Args[0], "-test.run=^$").Run(); err != nil {
		t.Fatal(err)
	}
	conn, err := net.DialTimeout("tcp4", "1.1.1.1:80", 5*time.Second)
	if err != nil {
		t.Skipf("no network: %v", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("HEAD / HTTP/1.0\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Read(make([]byte, 4096)); err != nil {
		t.Fatal(err)
	}

	childSeen := func() bool {
		calls := processes.list()
		i := slices.IndexFunc(calls, func(call string) bool {
			return strings.HasPrefix(call, "started ") && strings.HasSuffix(call, `\`+filepath.Base(os.Args[0]))
		})
		return i >= 0 && slices.Contains(calls[i:], "exited "+strings.Fields(calls[i])[1])
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		mu.Lock()
		seen := own
		mu.Unlock()
		if seen.Sent > 0 && seen.Received > 0 && childSeen() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("own traffic %+v, child process seen: %v", seen, childSeen())
		}
		time.Sleep(50 * time.Millisecond)
	}

	cancel()
	if err := wait(t, done); err != nil {
		t.Fatalf("Run = %v, want nil after cancelling", err)
	}
}
