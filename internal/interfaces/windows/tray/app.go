// Package tray shows live telemetry in the Windows notification area.
package tray

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	apptelemetry "usage_monitor/internal/app/telemetry"
	"usage_monitor/internal/domain/telemetry"
	"usage_monitor/internal/interfaces/windows/shell"
)

// Collector runs the sampling loop until ctx is cancelled.
type Collector interface {
	Run(ctx context.Context, handle func(telemetry.MetricSample), report apptelemetry.ErrorReporter) error
}

// icon is the part of shell.NotifyIcon the app draws on.
type icon interface {
	SetIcon(png []byte)
	SetTooltip(text string)
	Run(ctx context.Context) error
}

type App struct {
	aggregator   *apptelemetry.Aggregator
	collector    Collector
	icon         icon
	lightTaskbar func() bool
	now          func() time.Time
	quit         context.CancelFunc

	mu       sync.Mutex
	paused   bool
	shown    view
	lastIcon iconKey
}

// view is everything on screen, as text.
type view struct {
	tooltip string
	lines   []string
}

type iconKey struct {
	download, upload string
	light            bool
}

func New(collector Collector, aggregator *apptelemetry.Aggregator) *App {
	a := &App{
		collector:    collector,
		aggregator:   aggregator,
		lightTaskbar: lightTaskbar,
		now:          time.Now,
		shown:        view{tooltip: "usage_monitor: waiting for data", lines: []string{"Status: waiting for data"}},
	}
	a.icon = shell.NewNotifyIcon(shell.Options{Menu: a.menu})
	return a
}

// Run shows the tray until ctx is cancelled or the user quits.
func (a *App) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	a.quit = cancel

	var background sync.WaitGroup
	// Deferred calls run last to first: cancel, then wait.
	defer background.Wait()
	defer cancel()

	background.Go(func() { a.collect(ctx) })
	background.Go(func() { a.refreshEverySecond(ctx) })

	return a.icon.Run(ctx)
}

func (a *App) collect(ctx context.Context) {
	lastError := ""
	err := a.collector.Run(ctx, func(sample telemetry.MetricSample) {
		if lastError != "" {
			log.Printf("collection works again")
			lastError = ""
		}
		a.aggregator.Build(sample, a.now())
		a.refresh()
	}, func(err error) {
		// The same failure repeats every poll; log it once.
		if err.Error() != lastError {
			log.Printf("collection failed: %v", err)
			lastError = err.Error()
		}
		a.aggregator.Fail(err)
		a.refresh()
	})
	if err != nil && ctx.Err() == nil {
		log.Printf("collection stopped: %v", err)
		a.aggregator.Fail(err)
		a.refresh()
	}
}

// refreshEverySecond notices when samples stop arriving.
func (a *App) refreshEverySecond(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	a.refresh()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.refresh()
		}
	}
}

func (a *App) refresh() {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.paused {
		return
	}
	state, ok := a.aggregator.Current(a.now())
	next := a.shown
	key := iconKey{download: "0", upload: "0", light: a.lightTaskbar()}
	if ok {
		next = describe(state)
		key.download = formatSpeed(state.NetworkInBytesPerSec)
		key.upload = formatSpeed(state.NetworkOutBytesPerSec)
		if state.Status == apptelemetry.HealthDegraded {
			// Old numbers must not look live.
			key.download, key.upload = "--", "--"
		}
	}
	if key != a.lastIcon {
		a.icon.SetIcon(drawSpeedIcon(key.download, key.upload, colorsFor(key.light)))
		a.lastIcon = key
	}
	a.shown = next
	a.icon.SetTooltip(next.tooltip)
}

func (a *App) menu() []shell.MenuItem {
	a.mu.Lock()
	defer a.mu.Unlock()

	var items []shell.MenuItem
	if a.paused {
		items = append(items, shell.MenuItem{Title: "Display paused"})
	}
	for _, line := range a.shown.lines {
		items = append(items, shell.MenuItem{Title: line})
	}
	toggle := shell.MenuItem{Title: "Pause display", Click: func() { a.setPaused(true) }}
	if a.paused {
		toggle = shell.MenuItem{Title: "Resume display", Click: func() { a.setPaused(false) }}
	}
	return append(items,
		shell.MenuItem{},
		toggle,
		shell.MenuItem{Title: "Quit", Click: func() { a.quit() }},
	)
}

func (a *App) setPaused(paused bool) {
	a.mu.Lock()
	a.paused = paused
	if paused {
		a.icon.SetTooltip("usage_monitor: display paused")
	}
	a.mu.Unlock()
	a.refresh()
}

func colorsFor(light bool) iconColors {
	if light {
		return lightTaskbarColors
	}
	return darkTaskbarColors
}

func describe(state apptelemetry.State) view {
	download, upload := formatMbps(state.NetworkInBytesPerSec), formatMbps(state.NetworkOutBytesPerSec)
	memory := formatUsedOfTotal(state.MemoryUsedBytes, state.MemoryTotalBytes)
	latency := "no reply"
	if state.LatencyAvailable {
		latency = fmt.Sprintf("%d ms", state.Latency.Round(time.Millisecond).Milliseconds())
	}

	status := "Status: " + string(state.Status)
	if len(state.Reasons) > 0 {
		status += " (" + strings.Join(state.Reasons, ", ") + ")"
	}
	lines := []string{
		status,
		fmt.Sprintf("Download: %s", download),
		fmt.Sprintf("Upload: %s", upload),
		fmt.Sprintf("CPU: %.0f%%", state.CPUPercent),
		"Memory: " + memory,
	}
	// Windows cuts the tooltip at 127 characters, so it stays short.
	tooltip := []string{
		fmt.Sprintf("Down %s, up %s", download, upload),
		fmt.Sprintf("CPU %.0f%%, memory %s", state.CPUPercent, memory),
	}
	if state.GPUAvailable {
		gpuMemory := formatUsedOfTotal(state.GPUMemoryUsedBytes, state.GPUMemoryTotalBytes)
		lines = append(lines, fmt.Sprintf("GPU: %.0f%%", state.GPUPercent), "GPU memory: "+gpuMemory)
		tooltip = append(tooltip, fmt.Sprintf("GPU %.0f%%, %s", state.GPUPercent, gpuMemory))
	}
	if state.ProbeAvailable {
		lines = append(lines, "Latency: "+latency, fmt.Sprintf("Failed connections: %.0f%%", state.PacketLossPercent))
	}
	if state.Status == apptelemetry.HealthDegraded {
		tooltip = append([]string{"Not updating: see menu"}, tooltip...)
	}

	return view{tooltip: strings.Join(tooltip, "\n"), lines: lines}
}

func formatMbps(bytesPerSec float64) string {
	return fmt.Sprintf("%.1f Mbps", bytesToMbps(bytesPerSec))
}

func formatUsedOfTotal(used, total uint64) string {
	return fmt.Sprintf("%.1f of %.1f GB", bytesToGB(used), bytesToGB(total))
}

// Network speeds use decimal units: 1 Mbps is 1,000,000 bits per second.
func bytesToMbps(value float64) float64 {
	return value * 8 / 1_000_000
}

// Memory uses binary units, as Windows itself does.
func bytesToGB(value uint64) float64 {
	return float64(value) / (1024 * 1024 * 1024)
}
