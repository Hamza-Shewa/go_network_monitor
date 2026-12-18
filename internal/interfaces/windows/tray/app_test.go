package tray

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf16"

	apptelemetry "usage_monitor/internal/app/telemetry"
	"usage_monitor/internal/domain/telemetry"
	"usage_monitor/internal/protocol"
)

// fakeIcon records what the app draws and runs until cancelled.
type fakeIcon struct {
	mu       sync.Mutex
	icons    int
	tooltip  string
	messages []string
}

func (f *fakeIcon) SetIcon([]byte) { f.mu.Lock(); f.icons++; f.mu.Unlock() }
func (f *fakeIcon) SetTooltip(text string) {
	f.mu.Lock()
	f.tooltip = text
	f.mu.Unlock()
}
func (f *fakeIcon) ShowMessage(title, text string) {
	f.mu.Lock()
	f.messages = append(f.messages, title+": "+text)
	f.mu.Unlock()
}
func (f *fakeIcon) Run(ctx context.Context) error { <-ctx.Done(); return nil }

type collectorFunc func(ctx context.Context, handle func(telemetry.MetricSample), report apptelemetry.ErrorReporter) error

func (f collectorFunc) Run(ctx context.Context, handle func(telemetry.MetricSample), report apptelemetry.ErrorReporter) error {
	return f(ctx, handle, report)
}

func testApp(collector Collector) (*App, *fakeIcon) {
	app := New(collector, apptelemetry.NewAggregator(apptelemetry.DefaultThresholds()), Options{
		Alerts:       func(context.Context, int64, int) ([]protocol.Alert, error) { return nil, nil },
		ServiceState: func() ServiceState { return ServiceUnknown },
		OpenWindow:   func(string) {},
	})
	fake := &fakeIcon{}
	app.icon = fake
	app.lightTaskbar = func() bool { return false }
	return app, fake
}

func clickMenu(t *testing.T, app *App, title string) {
	t.Helper()
	for _, item := range app.menu() {
		if item.Title == title && item.Click != nil {
			item.Click()
			return
		}
	}
	t.Fatalf("menu has no item %q", title)
}

func menuText(app *App) string {
	var lines []string
	for _, item := range app.menu() {
		lines = append(lines, item.Title)
	}
	return strings.Join(lines, "\n")
}

func TestShowsDegradedWhenSamplesStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		app, icon := testApp(collectorFunc(func(ctx context.Context, handle func(telemetry.MetricSample), _ apptelemetry.ErrorReporter) error {
			handle(telemetry.MetricSample{Timestamp: time.Now(), Network: telemetry.NetworkUsage{BytesReceivedPerSec: 1_250_000}})
			<-ctx.Done() // hangs: no more samples and no error
			return ctx.Err()
		}))
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- app.Run(ctx) }()

		time.Sleep(5 * time.Second)
		if text := menuText(app); !strings.Contains(text, "Status: healthy") || !strings.Contains(text, "Download: 10.0 Mbps") {
			t.Fatalf("menu after 5s:\n%s", text)
		}
		time.Sleep(7 * time.Second)
		if text := menuText(app); !strings.Contains(text, "Status: degraded (no new data)") {
			t.Fatalf("menu after 12s still looks live:\n%s", text)
		}
		if !strings.HasPrefix(icon.tooltip, "Not updating") {
			t.Fatalf("tooltip = %q", icon.tooltip)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestShowsCollectionError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		app, _ := testApp(collectorFunc(func(ctx context.Context, _ func(telemetry.MetricSample), report apptelemetry.ErrorReporter) error {
			report(errors.New("access denied"))
			<-ctx.Done()
			return ctx.Err()
		}))
		go app.Run(t.Context())
		synctest.Wait()
		if text := menuText(app); !strings.Contains(text, "collection failing: access denied") {
			t.Fatalf("menu hides the error:\n%s", text)
		}
	})
}

func TestQuitStopsEverything(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		collectorStopped := false
		app, _ := testApp(collectorFunc(func(ctx context.Context, _ func(telemetry.MetricSample), _ apptelemetry.ErrorReporter) error {
			<-ctx.Done()
			collectorStopped = true
			return ctx.Err()
		}))
		done := make(chan error, 1)
		go func() { done <- app.Run(context.Background()) }()
		synctest.Wait()

		clickMenu(t, app, "Quit")
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if !collectorStopped {
			t.Fatal("Run returned before the collector stopped")
		}
	})
}

func TestPauseFreezesDisplayAndResumeShowsCurrentNumbers(t *testing.T) {
	app, icon := testApp(nil)
	now := time.Now()
	app.now = func() time.Time { return now }
	show := func(percent float64) {
		app.aggregator = apptelemetry.NewAggregator(apptelemetry.DefaultThresholds())
		app.aggregator.Build(telemetry.MetricSample{Timestamp: now, System: telemetry.SystemUsage{CPUPercent: percent}}, now)
		app.refresh()
	}

	show(10)
	clickMenu(t, app, "Pause display")
	show(20)
	if text := menuText(app); !strings.Contains(text, "CPU: 10%") || !strings.Contains(text, "Display paused") {
		t.Fatalf("paused menu:\n%s", text)
	}
	if !strings.Contains(icon.tooltip, "paused") {
		t.Fatalf("paused tooltip = %q", icon.tooltip)
	}
	clickMenu(t, app, "Resume display")
	if text := menuText(app); !strings.Contains(text, "CPU: 20%") || strings.Contains(text, "Display paused") {
		t.Fatalf("resumed menu:\n%s", text)
	}
}

func TestIconIsRedrawnOnlyWhenItChanges(t *testing.T) {
	app, icon := testApp(nil)
	light := false
	app.lightTaskbar = func() bool { return light }
	now := time.Now()
	app.now = func() time.Time { return now }
	app.aggregator.Build(telemetry.MetricSample{Timestamp: now}, now)

	app.refresh()
	app.refresh()
	if icon.icons != 1 {
		t.Fatalf("drawn %d times, want 1", icon.icons)
	}
	light = true
	app.refresh()
	if icon.icons != 2 {
		t.Fatalf("drawn %d times after a theme change, want 2", icon.icons)
	}
}

func TestTooltipFitsWindowsLimit(t *testing.T) {
	const gb = 1 << 30
	state := apptelemetry.State{
		Status: apptelemetry.HealthDegraded, CPUPercent: 100, GPUAvailable: true, GPUPercent: 100,
		MemoryUsedBytes: 120 * gb, MemoryTotalBytes: 128 * gb, GPUMemoryUsedBytes: 20 * gb, GPUMemoryTotalBytes: 24 * gb,
		NetworkInBytesPerSec: 125_000_000, NetworkOutBytesPerSec: 125_000_000,
	}
	if got := len(utf16.Encode([]rune(describe(state).tooltip))); got > 127 {
		t.Fatalf("tooltip is %d characters, Windows cuts at 127", got)
	}
}

func TestFormatSpeedAlwaysFitsTheIcon(t *testing.T) {
	tests := map[float64]string{ // bits per second
		0: "0", 900: "0", 1_000: "1.0K", 9_940: "9.9K", 9_960: "10K", 999_400: "999K",
		999_600: "1.0M", 12_300_000: "12M", 940_000_000: "940M", 999_900_000: "1.0G", 2_500_000_000: "2.5G",
		5e15: "999G",
	}
	for bits, want := range tests {
		got := formatSpeed(bits / 8)
		if got != want {
			t.Errorf("formatSpeed(%v bps) = %q, want %q", bits, got, want)
		}
		if width := textWidth(got); width > iconSize {
			t.Errorf("%q is %d pixels wide, icon is %d", got, width, iconSize)
		}
	}
}

func TestSpeedIconDrawsBothLines(t *testing.T) {
	img, err := png.Decode(bytes.NewReader(drawSpeedIcon("12M", "1.0G", lightTaskbarColors)))
	if err != nil {
		t.Fatal(err)
	}
	if size := img.Bounds().Size(); size.X != iconSize || size.Y != iconSize {
		t.Fatalf("icon is %v", size)
	}
	var top, bottom int
	for y := range iconSize {
		for x := range iconSize {
			if _, _, _, alpha := img.At(x, y).RGBA(); alpha > 0 {
				if y < iconSize/2 {
					top++
				} else {
					bottom++
				}
			}
		}
	}
	if top == 0 || bottom == 0 {
		t.Fatalf("drawn pixels: %d above, %d below", top, bottom)
	}
}

func TestBytesToMbpsUsesDecimalMegabits(t *testing.T) {
	if got := bytesToMbps(125_000); got != 1 {
		t.Fatalf("bytesToMbps(125000) = %v, want 1", got)
	}
}

func TestEveryIconCharacterHasAFullGlyph(t *testing.T) {
	for _, ch := range "0123456789.KMG-" {
		glyph, ok := hugeFont[ch]
		if !ok {
			t.Errorf("no glyph for %q", ch)
			continue
		}
		if len(glyph) != 14 {
			t.Errorf("glyph %q has %d rows, want 14", ch, len(glyph))
		}
		for _, row := range glyph {
			if len(row) != len(glyph[0]) {
				t.Errorf("glyph %q has uneven rows", ch)
				break
			}
		}
	}
}
