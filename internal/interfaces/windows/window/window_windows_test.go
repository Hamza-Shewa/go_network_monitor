package window

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"usage_monitor/internal/domain/telemetry"
)

// webviewExecuteScript is only needed to play a hostile page.
const webviewExecuteScript = 29

func TestStructSizesMatchWindows(t *testing.T) {
	if got := unsafe.Sizeof(windowClass{}); got != 80 {
		t.Errorf("windowClass is %d bytes, want 80", got)
	}
	if got := unsafe.Sizeof(minMaxInfo{}); got != 40 {
		t.Errorf("minMaxInfo is %d bytes, want 40", got)
	}
}

func TestIconIsAPictureOfTheAskedSize(t *testing.T) {
	for _, size := range []int{16, 20, 32, 48, 64} {
		data, err := drawIcon(size)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds().Dx() != size || img.Bounds().Dy() != size {
			t.Errorf("size %d: got %v", size, img.Bounds())
		}
		if _, _, _, alpha := img.At(0, 0).RGBA(); alpha != 0 {
			t.Errorf("size %d: the corner is not rounded", size)
		}
	}
}

func TestRunChecksItsOptions(t *testing.T) {
	api := apiFunc(func(context.Context, string) (json.RawMessage, error) { return nil, nil })
	for name, options := range map[string]Options{
		"no API":         {DataDir: t.TempDir()},
		"no data folder": {API: api},
		"unknown tab":    {API: api, DataDir: t.TempDir(), StartTab: "settings"},
	} {
		if err := Run(t.Context(), options); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

const testTitle = "Usage Monitor test"

// openTestWindow shows a real window for a moment.
func openTestWindow(ctx context.Context, t *testing.T, api API, system SystemFunc) <-chan error {
	t.Helper()
	if err := checkRuntime(); errors.Is(err, ErrRuntimeMissing) {
		t.Skip(err)
	}
	// Not t.TempDir: the browser may hold its files a little longer than the
	// window lives, and that must not fail the test.
	dir, err := os.MkdirTemp("", "usage_monitor_test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for range 20 {
			if os.RemoveAll(dir) == nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Options{Title: testTitle, API: api, System: system, DataDir: dir}) }()
	return done
}

func waitFor(t *testing.T, what string, events <-chan string, want string, limit time.Duration) {
	t.Helper()
	timeout := time.After(limit)
	for {
		select {
		case got := <-events:
			if strings.HasPrefix(got, want) {
				return
			}
		case <-timeout:
			t.Fatalf("gave up waiting for %s", what)
		}
	}
}

func TestWindowWorksWhileTheServiceIsSlow(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	events := make(chan string, 1000)
	api := apiFunc(func(ctx context.Context, path string) (json.RawMessage, error) {
		events <- path
		if strings.HasPrefix(path, "/v1/live") {
			<-ctx.Done() // a service that never answers
			return nil, ctx.Err()
		}
		return json.RawMessage(`{"version":1,"startedAt":1}`), nil
	})
	done := openTestWindow(ctx, t, api, func() (telemetry.MetricSample, bool) {
		events <- "system"
		return telemetry.MetricSample{Timestamp: time.Now()}, true
	})

	// That the page asks at all shows that its scripts may run.
	waitFor(t, "the first live request", events, "/v1/live", 30*time.Second)
	for range 2 {
		waitFor(t, "the page to carry on", events, "system", 5*time.Second) // the live request hangs for longer
	}

	// Our page must stay, or the one that replaced it could read the traffic.
	h := onlyHost(t)
	var once sync.Once
	ran := make(chan error, 1)
	h.enqueue(func() {
		script := windows.StringToUTF16Ptr(`window.open("about:blank"); location.href = "http://127.0.0.1:9/elsewhere"; location.reload()`)
		err := comCall(h.webview, webviewExecuteScript, uintptr(unsafe.Pointer(script)), 0)
		once.Do(func() { ran <- err })
	})
	if err := <-ran; err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	for len(events) > 0 {
		<-events
	}
	for range 2 {
		waitFor(t, "the page to survive leaving", events, "system", 5*time.Second)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run = %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the window did not close")
	}
}

func TestWindowClosesWhileItStarts(t *testing.T) {
	for _, delay := range []time.Duration{0, 30, 100, 200, 400, 700} {
		delay *= time.Millisecond
		t.Run(delay.String(), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), delay)
			defer cancel()
			done := openTestWindow(ctx, t, apiFunc(func(context.Context, string) (json.RawMessage, error) {
				return nil, errors.New("not used")
			}), nil)
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("Run = %v, want nil", err)
				}
			case <-time.After(delay + 10*time.Second):
				t.Fatal("the window did not close")
			}
		})
	}
}

func onlyHost(t *testing.T) *host {
	t.Helper()
	var found []*host
	hosts.Range(func(_, value any) bool {
		found = append(found, value.(*host))
		return true
	})
	if len(found) != 1 {
		t.Fatalf("found %d windows, want 1", len(found))
	}
	return found[0]
}

func TestShowSwitchesTheOpenWindowToATab(t *testing.T) {
	if Show(testTitle, "alerts") {
		t.Fatal("showed a window that is not open")
	}
	ctx, cancel := context.WithCancel(t.Context())
	events := make(chan string, 1000)
	done := openTestWindow(ctx, t, apiFunc(func(_ context.Context, path string) (json.RawMessage, error) {
		events <- path
		return json.RawMessage(`[]`), nil
	}), nil)
	defer func() { cancel(); <-done }()
	waitFor(t, "the page", events, "/v1/live", 30*time.Second)

	if Show("another title", "alerts") {
		t.Fatal("showed a window with another title")
	}
	h := onlyHost(t)
	procPostMessage.Call(uintptr(h.handle), wmShowTab, 99, 0) // from a program that means harm
	if !Show(testTitle, "alerts") {
		t.Fatal("did not find the open window")
	}
	waitFor(t, "the Alerts tab", events, "/v1/alerts", 10*time.Second)
}

func TestShowWorksWhileTheWindowIsStillStarting(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	events := make(chan string, 1000)
	done := openTestWindow(ctx, t, apiFunc(func(_ context.Context, path string) (json.RawMessage, error) {
		events <- path
		return json.RawMessage(`[]`), nil
	}), nil)
	defer func() { cancel(); <-done }()
	for start := time.Now(); !Show(testTitle, "alerts"); time.Sleep(time.Millisecond) {
		if time.Since(start) > 10*time.Second {
			t.Fatal("the window did not open")
		}
	}
	waitFor(t, "the Alerts tab", events, "/v1/alerts", 30*time.Second)
}
