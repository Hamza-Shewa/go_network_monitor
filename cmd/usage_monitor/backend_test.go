package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"usage_monitor/internal/domain/traffic"
	"usage_monitor/internal/infra/serviceclient"
	"usage_monitor/internal/infra/store"
	"usage_monitor/internal/infra/winsvc"
	"usage_monitor/internal/interfaces/windows/window"
)

var testApp = demoApp("Tool", `C:\tool.exe`)

// onePacket delivers a single transfer and then waits.
type onePacket struct{}

func (onePacket) App(uint32) traffic.App { return testApp }

func (onePacket) Run(ctx context.Context, handle func(traffic.Flow)) error {
	handle(traffic.Flow{ProcessID: 7, Bytes: traffic.Bytes{Received: 1000, Sent: 20}})
	<-ctx.Done()
	return nil
}

func TestBackendRecordsAnswersAndSavesOnStop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	history, err := store.Open(t.Context(), path, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	pipe := fmt.Sprintf(`\\.\pipe\usage_monitor_test_%d`, os.Getpid())
	listener, err := winio.ListenPipe(pipe, nil)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	ready, ended := make(chan struct{}), make(chan error, 1)
	go func() {
		ended <- runBackend(ctx, onePacket{}, onePacket{}, history, listener, func() { close(ready) })
	}()
	<-ready

	client := serviceclient.NewUnchecked(pipe)
	deadline := time.Now().Add(10 * time.Second)
	for {
		alerts, err := client.Alerts(ctx, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(alerts) == 1 && alerts[0].App.Name == "Tool" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("alerts = %+v, want one for Tool", alerts)
		}
		time.Sleep(50 * time.Millisecond)
	}

	cancel()
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	if err := history.Close(); err != nil {
		t.Fatal(err)
	}

	// Far less than a minute passed, so only the save at the end can have
	// stored this.
	if history, err = store.Open(t.Context(), path, time.Now); err != nil {
		t.Fatal(err)
	}
	defer history.Close()
	usage, err := history.UsageByApp(t.Context(), time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if want := (traffic.Usage{App: testApp, Bytes: traffic.Bytes{Received: 1000, Sent: 20}}); len(usage) != 1 || usage[0] != want {
		t.Fatalf("saved usage = %+v, want %+v", usage, want)
	}
}

// TestDamagedHistoryIsReplaced damages the start of the file, which opening
// notices, and each later page in turn, which only shows while recording.
func TestDamagedHistoryIsReplaced(t *testing.T) {
	dir := t.TempDir()
	healthy := filepath.Join(dir, "healthy.db")
	if err := withHistory(t.Context(), healthy, func(history *store.Store) error {
		return fillDemoHistory(t.Context(), history, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(healthy)
	if err != nil {
		t.Fatal(err)
	}

	const pageSize = 4096
	replaced := 0
	for page := range 10 {
		t.Run(fmt.Sprintf("page %d", page+1), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "history.db")
			damaged := slices.Clone(content)
			for i := range pageSize {
				damaged[page*pageSize+i] = 0xAA
			}
			if err := os.WriteFile(path, damaged, 0o600); err != nil {
				t.Fatal(err)
			}

			pipe := fmt.Sprintf(`\\.\pipe\usage_monitor_test_%d_%d`, os.Getpid(), page)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			runs := 0
			err := recordHistory(ctx, path, func(history *store.Store) error {
				runs++
				listener, err := winio.ListenPipe(pipe, nil)
				if err != nil {
					return err
				}
				return runBackend(ctx, onePacket{}, onePacket{}, history, listener, func() {
					// Read everything, then stop.
					go func() {
						defer cancel()
						client := serviceclient.NewUnchecked(pipe)
						now := time.Now().UnixMilli()
						_, usageErr := client.Get(ctx, fmt.Sprintf("/v1/apps?from=0&to=%d", now))
						_, alertErr := client.Alerts(ctx, 0, 100)
						if usageErr != nil || alertErr != nil {
							<-ctx.Done() // the damage ends this run by itself
						}
					}()
				})
			})
			if err != nil {
				t.Fatalf("recording did not recover: %v", err)
			}
			copies, err := filepath.Glob(path + ".damaged-*[0-9]")
			if err != nil {
				t.Fatal(err)
			}
			if page == 0 && len(copies) != 1 {
				t.Fatal("the damaged file was not kept")
			}
			if runs == 2 && len(copies) != 1 {
				t.Errorf("recording started again, but kept %d damaged files", len(copies))
			}
			replaced += runs - 1
		})
	}
	// Some pages are never read here, but damage that shows up while recording
	// must be noticed on others.
	if replaced < 3 {
		t.Errorf("only %d of 10 damaged pages were noticed while recording", replaced)
	}
}

func TestDemoHistoryLeavesOneAppForTheAlert(t *testing.T) {
	now := time.Now()
	history, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "history.db"), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer history.Close()
	if err := fillDemoHistory(t.Context(), history, now); err != nil {
		t.Fatal(err)
	}
	known, err := history.KnownApps(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	last := demoApps[len(demoApps)-1].app
	for _, id := range known {
		if id == last.ID {
			t.Fatal("the last demo app is already known, so it cannot raise an alert")
		}
	}
	if usage, err := history.UsageByApp(t.Context(), now.AddDate(0, 0, -20), now.AddDate(0, 0, -10)); err != nil || len(usage) < 5 {
		t.Fatalf("10 days of old usage = %v, %v", usage, err)
	}
}

func TestMissingServiceIsExplained(t *testing.T) {
	if state, err := winsvc.Query(); err != nil || state != winsvc.NotInstalled {
		t.Skip("the service is installed here")
	}
	_, err := serviceAPI{serviceclient.NewUnchecked(`\\.\pipe\usage_monitor_nobody`)}.Get(t.Context(), "/v1/status")
	if !errors.Is(err, window.ErrServiceNotInstalled) {
		t.Fatalf("err = %v, want ErrServiceNotInstalled", err)
	}
}

func TestWrongArgumentsAreRefused(t *testing.T) {
	for _, args := range [][]string{{"nonsense"}, {"tray", "extra"}, {"window", "-nonsense"}} {
		if err := run(args[0], args[1:]); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
}

func TestOnlyOneInstance(t *testing.T) {
	name := fmt.Sprintf("usage_monitor_test_%d", os.Getpid())
	first, release, err := onlyInstance(name)
	if err != nil || !first {
		t.Fatalf("first = %v, %v", first, err)
	}
	second, releaseSecond, err := onlyInstance(name)
	if err != nil || second {
		t.Fatalf("second instance = %v, %v", second, err)
	}
	releaseSecond()
	release()
	again, releaseAgain, err := onlyInstance(name)
	if err != nil || !again {
		t.Fatalf("after release = %v, %v", again, err)
	}
	releaseAgain()
}

// A write-ahead file left next to a new database would be replayed into it.
func TestSetAsideMovesTheWriteAheadFilesToo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.WriteFile(path+suffix, []byte("content"+suffix), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := setAside(path, errors.New("damaged")); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(path + "*"); len(left) != 3 {
		t.Fatalf("files = %v, want three", left)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if _, err := os.Stat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s stayed", path+suffix)
		}
		moved, _ := filepath.Glob(path + ".damaged-*[0-9]" + suffix)
		if len(moved) != 1 {
			t.Errorf("%d copies of %q", len(moved), suffix)
			continue
		}
		if data, _ := os.ReadFile(moved[0]); string(data) != "content"+suffix {
			t.Errorf("%s holds %q", moved[0], data)
		}
	}
}

func TestPlantedLibrariesAreNotLoaded(t *testing.T) {
	// A process cannot undo this, so it happens in one of its own.
	if os.Getenv("USAGE_MONITOR_TEST_PLANTED") == "" {
		folder := t.TempDir()
		system, err := windows.GetSystemDirectory()
		if err != nil {
			t.Fatal(err)
		}
		library, err := os.ReadFile(filepath.Join(system, "version.dll"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "usage_monitor_planted.dll"), library, 0o600); err != nil {
			t.Fatal(err)
		}
		command := exec.Command(os.Args[0], "-test.run=^TestPlantedLibrariesAreNotLoaded$", "-test.v")
		command.Dir = folder
		command.Env = append(os.Environ(), "USAGE_MONITOR_TEST_PLANTED=1", "PATH="+folder)
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	if library, err := windows.LoadLibrary("usage_monitor_planted.dll"); err != nil {
		t.Fatalf("this test is of no use, the library cannot be loaded anyway: %v", err)
	} else {
		windows.FreeLibrary(library)
	}
	useSystemLibrariesOnly()
	if _, err := windows.LoadLibrary("usage_monitor_planted.dll"); err == nil {
		t.Fatal("loaded a library from the current folder")
	}
	if _, err := windows.LoadLibrary("version.dll"); err != nil {
		t.Fatalf("system libraries must still load: %v", err)
	}
}
