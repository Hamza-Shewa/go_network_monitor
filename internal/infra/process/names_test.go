package process

import (
	"errors"
	"sync"
	"testing"
	"time"

	"usage_monitor/internal/domain/traffic"
)

// world stands in for Windows and the clock.
type world struct {
	now          time.Time
	paths        map[uint32]string
	descriptions map[string]string

	lookups int
	reads   int
}

func newWorld() (*world, *Names) {
	w := &world{now: time.Unix(1_000_000, 0), paths: map[uint32]string{}, descriptions: map[string]string{}}
	return w, &Names{
		now: func() time.Time { return w.now },
		lookup: func(id uint32) (string, error) {
			w.lookups++
			if path, ok := w.paths[id]; ok {
				return path, nil
			}
			return "", errors.New("no such process")
		},
		devices: &deviceMap{read: func() map[string]string {
			return map[string]string{"C:": `\Device\HarddiskVolume3`}
		}},
		describe: &descriptions{start: func(work func()) { work() }, read: func(path string) string {
			w.reads++
			return w.descriptions[path]
		}},
		entries: make(map[uint32]*entry),
	}
}

func expectApp(t *testing.T, n *Names, id uint32, want traffic.App) {
	t.Helper()
	if got := n.App(id); got != want {
		t.Fatalf("App(%d) = %+v, want %+v", id, got, want)
	}
}

var unknown = traffic.AppFromPath("")

func TestStartedProcessIsKnownWithoutALookup(t *testing.T) {
	w, n := newWorld()
	w.descriptions[`C:\Apps\chrome.exe`] = " Google  Chrome "
	want := traffic.App{ID: `c:\apps\chrome.exe`, Name: "Google Chrome", Path: `C:\Apps\chrome.exe`}

	n.Started(10, `\Device\HarddiskVolume3\Apps\chrome.exe`)
	n.Started(12, `\Device\HarddiskVolume3\Apps\chrome.exe`)
	for range 3 {
		expectApp(t, n, 10, want)
		expectApp(t, n, 12, want)
	}
	if w.lookups != 0 || w.reads != 1 {
		t.Fatalf("%d lookups and %d file reads, want 0 and 1", w.lookups, w.reads)
	}
}

func TestLookupIsRemembered(t *testing.T) {
	w, n := newWorld()
	w.paths[10] = `C:\Apps\tool.exe`
	want := traffic.AppFromPath(`C:\Apps\tool.exe`)

	expectApp(t, n, 10, want)
	w.now = w.now.Add(24 * time.Hour)
	expectApp(t, n, 10, want)
	if w.lookups != 1 || w.reads != 1 {
		t.Fatalf("%d lookups and %d file reads, want 1 each", w.lookups, w.reads)
	}
}

func TestFailedLookupIsRememberedBriefly(t *testing.T) {
	w, n := newWorld()
	for range 100 {
		expectApp(t, n, 10, unknown)
	}
	if w.lookups != 1 {
		t.Fatalf("%d lookups for one busy unknown process, want 1", w.lookups)
	}

	w.paths[10] = `C:\a.exe`
	w.now = w.now.Add(unknownFor - time.Nanosecond)
	expectApp(t, n, 10, unknown)
	w.now = w.now.Add(time.Nanosecond)
	expectApp(t, n, 10, traffic.AppFromPath(`C:\a.exe`))
}

func TestWindowsItself(t *testing.T) {
	w, n := newWorld()
	n.Started(200, "Registry")
	for _, id := range []uint32{0, 4, 200} {
		expectApp(t, n, id, traffic.System())
	}
	if w.lookups != 0 || w.reads != 0 {
		t.Fatalf("%d lookups and %d file reads, want none", w.lookups, w.reads)
	}
}

func TestReusedProcessID(t *testing.T) {
	w, n := newWorld()
	n.Started(10, `C:\old.exe`)
	expectApp(t, n, 10, traffic.AppFromPath(`C:\old.exe`))
	n.Exited(10)
	n.Started(10, `C:\new.exe`)
	expectApp(t, n, 10, traffic.AppFromPath(`C:\new.exe`))

	// The exit of the old process must not end the new one.
	w.now = w.now.Add(time.Hour)
	expectApp(t, n, 10, traffic.AppFromPath(`C:\new.exe`))

	// A start without a readable name still replaces the old program.
	w.paths[10] = `C:\third.exe`
	n.Started(10, "")
	expectApp(t, n, 10, traffic.AppFromPath(`C:\third.exe`))
}

func TestLateEventsAfterExit(t *testing.T) {
	w, n := newWorld()
	n.Started(10, `C:\a.exe`)
	n.Exited(10)
	w.now = w.now.Add(exitedFor / 2)
	// A second exit event does not extend the time.
	n.Exited(10)
	w.now = w.now.Add(exitedFor/2 - time.Nanosecond)
	expectApp(t, n, 10, traffic.AppFromPath(`C:\a.exe`))

	w.now = w.now.Add(time.Nanosecond)
	expectApp(t, n, 10, unknown)
	n.Exited(99) // never seen
}

func TestResetForgetsProcesses(t *testing.T) {
	w, n := newWorld()
	n.Started(10, `C:\a.exe`)
	n.Reset()
	w.paths[10] = `C:\b.exe`
	expectApp(t, n, 10, traffic.AppFromPath(`C:\b.exe`))
}

func TestStartDuringLookupWins(t *testing.T) {
	_, n := newWorld()
	n.lookup = func(uint32) (string, error) {
		n.Started(10, `C:\new.exe`)
		return `C:\old.exe`, nil
	}
	expectApp(t, n, 10, traffic.AppFromPath(`C:\new.exe`))
}

func TestSlowFileBlocksNothing(t *testing.T) {
	_, n := newWorld()
	n.describe.start = func(work func()) { go work() }
	reading, release := make(chan struct{}), make(chan struct{})
	n.describe.read = func(string) string {
		close(reading)
		<-release
		return "Slow app"
	}

	n.Started(10, `C:\slow.exe`)
	answered := make(chan traffic.App)
	go func() { answered <- n.App(10) }()
	select {
	case app := <-answered:
		if want := traffic.AppFromPath(`C:\slow.exe`); app != want {
			t.Fatalf("App = %+v, want the file name until the description is known", app)
		}
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("App waits for the file")
	}
	<-reading
	n.Exited(10)
	close(release)

	deadline := time.Now().Add(5 * time.Second)
	for n.App(10).Name != "Slow app" {
		if time.Now().After(deadline) {
			t.Fatalf("name = %q, want the description", n.App(10).Name)
		}
		time.Sleep(time.Millisecond)
	}
	if n.entries[10].expires.IsZero() {
		t.Fatal("the exit during the read was lost")
	}
}

func TestMemoryIsBounded(t *testing.T) {
	w, n := newWorld()
	for id := uint32(100); id < 1100; id++ {
		n.Started(id, `C:\a.exe`)
		n.Exited(id)
		n.App(id + 10_000)
	}
	w.now = w.now.Add(exitedFor)
	n.Started(10, `C:\a.exe`)
	if len(n.entries) != 1 {
		t.Fatalf("%d entries after everything expired, want 1", len(n.entries))
	}

	// Exit events that never arrive.
	for id := uint32(100); id < 100+3*maxEntries; id++ {
		n.Started(id, `C:\a.exe`)
		if len(n.entries) > maxEntries {
			t.Fatalf("%d entries, want at most %d", len(n.entries), maxEntries)
		}
	}
}

func TestNetworkProgramsAreNotRead(t *testing.T) {
	w, n := newWorld()
	for id, path := range map[uint32]string{
		10: `\\server\share\a.exe`,
		12: `\Device\Mup\server\share\a.exe`,
	} {
		n.Started(id, path)
		expectApp(t, n, id, traffic.AppFromPath(path))
	}
	if w.reads != 0 {
		t.Fatalf("%d file reads, want none", w.reads)
	}
}

func TestConcurrentUse(t *testing.T) {
	_, n := newWorld()
	n.lookup = func(uint32) (string, error) { return `C:\a.exe`, nil }
	n.describe.read = func(string) string { return "A" }
	n.now = time.Now
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for i := range uint32(2000) {
				id := 10 + i%50
				switch i % 5 {
				case 0:
					n.Started(id, `\Device\HarddiskVolume3\a.exe`)
				case 1:
					n.Exited(id)
				default:
					// The file name stands in while another goroutine reads the file.
					if app := n.App(id); app.Name != "A" && app.Name != "a.exe" {
						t.Errorf("App(%d) = %+v", id, app)
						return
					}
				}
			}
		})
	}
	wg.Wait()
}
