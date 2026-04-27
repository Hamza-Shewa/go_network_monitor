package tray

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"sync"
	"time"

	"github.com/getlantern/systray"

	apptelemetry "usage_monitor/internal/app/telemetry"
	"usage_monitor/internal/domain/telemetry"
)

type App struct {
	aggregator     *apptelemetry.Aggregator
	service        *apptelemetry.Service
	updates        chan telemetry.MetricSample
	lastState      apptelemetry.State
	statusItem     *systray.MenuItem
	cpuItem        *systray.MenuItem
	memItem        *systray.MenuItem
	netItem        *systray.MenuItem
	gpuItem        *systray.MenuItem
	latencyItem    *systray.MenuItem
	packetLossItem *systray.MenuItem
	pauseItem      *systray.MenuItem
	resumeItem     *systray.MenuItem
	quitItem       *systray.MenuItem
	mu             sync.RWMutex
	paused         bool
}

func New(service *apptelemetry.Service, aggregator *apptelemetry.Aggregator) *App {
	return &App{
		service:    service,
		aggregator: aggregator,
		updates:    make(chan telemetry.MetricSample, 4),
	}
}

func (a *App) Run(ctx context.Context) error {
	go func() {
		_ = a.service.Run(ctx, func(sample telemetry.MetricSample) {
			select {
			case a.updates <- sample:
			default:
			}
		}, func(error) {})
	}()

	systray.Run(a.onReady, a.onExit)
	return nil
}

func (a *App) onReady() {
	systray.SetIcon(drawSpeedIcon(0, 0))
	systray.SetTitle("usage_monitor")
	systray.SetTooltip("usage_monitor - waiting for telemetry")

	a.statusItem = systray.AddMenuItem("Status: waiting", "Current telemetry state")
	a.cpuItem = systray.AddMenuItem("CPU: --%", "CPU usage percentage")
	a.memItem = systray.AddMenuItem("MEM: --", "Memory usage")
	a.netItem = systray.AddMenuItem("NET: --", "Network bandwidth (DL/UL)")
	a.gpuItem = systray.AddMenuItem("GPU: --%", "GPU usage")
	a.latencyItem = systray.AddMenuItem("LAT: --", "Latency probe")
	a.packetLossItem = systray.AddMenuItem("LOSS: --%", "Packet loss")
	a.pauseItem = systray.AddMenuItem("Pause updates", "Pause live telemetry display updates")
	a.resumeItem = systray.AddMenuItem("Resume updates", "Resume live telemetry display updates")
	a.quitItem = systray.AddMenuItem("Quit", "Exit usage_monitor")

	go a.consumeUpdates()
	go func() {
		for range a.pauseItem.ClickedCh {
			a.setPaused(true)
			a.refreshPausedUI()
		}
	}()
	go func() {
		for range a.resumeItem.ClickedCh {
			a.setPaused(false)
			a.refreshPausedUI()
		}
	}()
	go func() {
		for range a.quitItem.ClickedCh {
			systray.Quit()
		}
	}()
}

func (a *App) onExit() {}

func (a *App) consumeUpdates() {
	for sample := range a.updates {
		if a.isPaused() {
			continue
		}
		state := a.aggregator.Build(sample, time.Now())
		a.lastState = state
		a.refreshUI(state)
	}
}

func (a *App) refreshUI(state apptelemetry.State) {
	status := fmt.Sprintf("Status: %s", state.Status)
	if len(state.Reasons) > 0 {
		status = fmt.Sprintf("%s (%s)", status, strings.Join(state.Reasons, ", "))
	}
	taskbarSummary := buildTaskbarSummary(state)
	tooltipSummary := buildTooltipSummary(state)
	systray.SetTitle(taskbarSummary)
	systray.SetTooltip(tooltipSummary)
	if a.statusItem != nil {
		a.statusItem.SetTitle(status)
	}
	if a.cpuItem != nil {
		a.cpuItem.SetTitle(fmt.Sprintf("CPU: %.0f%%", state.CPUPercent))
	}
	if a.memItem != nil {
		a.memItem.SetTitle(fmt.Sprintf("MEM: %.1f/%.1f GB", bytesToGB(state.MemoryUsedBytes), bytesToGB(state.MemoryTotalBytes)))
	}
	if a.netItem != nil {
		a.netItem.SetTitle(fmt.Sprintf("DL %.1fMbps | UL %.1fMbps", bytesToMbps(state.NetworkInBytesPerSec), bytesToMbps(state.NetworkOutBytesPerSec)))
	}
	if a.gpuItem != nil {
		a.gpuItem.SetTitle(fmt.Sprintf("GPU: %.0f%%", state.GPUPercent))
	}
	if a.latencyItem != nil {
		a.latencyItem.SetTitle(fmt.Sprintf("LAT: %s", state.Latency))
	}
	if a.packetLossItem != nil {
		a.packetLossItem.SetTitle(fmt.Sprintf("LOSS: %.1f%%", state.PacketLossPercent))
	}

	// update icon to render speed directly into tray area
	systray.SetIcon(drawSpeedIcon(state.NetworkInBytesPerSec, state.NetworkOutBytesPerSec))
}

func (a *App) refreshPausedUI() {
	if a.isPaused() {
		if a.statusItem != nil {
			a.statusItem.SetTitle("Status: paused")
		}
		if a.cpuItem != nil {
			a.cpuItem.SetTitle("Telemetry display paused")
		}
		systray.SetTooltip("usage_monitor - telemetry display paused")
		return
	}
	if a.statusItem != nil {
		a.statusItem.SetTitle(fmt.Sprintf("Status: %s", a.lastState.Status))
	}
	a.refreshUI(a.lastState)
}

func (a *App) setPaused(paused bool) {
	a.mu.Lock()
	a.paused = paused
	a.mu.Unlock()
}

func (a *App) isPaused() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.paused
}

func iconBytes() []byte {
	pngBytes := iconPNG()
	var buf bytes.Buffer
	buf.Write([]byte{0, 0, 1, 0, 1, 0})
	buf.WriteByte(16)
	buf.WriteByte(16)
	buf.WriteByte(0)
	buf.WriteByte(0)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(32))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(pngBytes)))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(22))
	buf.Write(pngBytes)
	return buf.Bytes()
}

func iconPNG() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{R: 22, G: 163, B: 74, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func iconBytesForState(state apptelemetry.State) []byte {
	// choose color by CPU usage
	var col color.RGBA
	switch {
	case state.CPUPercent < 50:
		col = color.RGBA{R: 22, G: 163, B: 74, A: 255} // green
	case state.CPUPercent < 80:
		col = color.RGBA{R: 255, G: 193, B: 7, A: 255} // yellow
	default:
		col = color.RGBA{R: 220, G: 53, B: 69, A: 255} // red
	}

	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	// transparent background
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{R: 0, G: 0, B: 0, A: 0})
		}
	}
	// draw filled circle
	cx, cy, r := 8, 8, 6
	rr := r * r
	for y := cy - r; y <= cy+r; y++ {
		for x := cx - r; x <= cx+r; x++ {
			dx := x - cx
			dy := y - cy
			if dx*dx+dy*dy <= rr {
				img.Set(x, y, col)
			}
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	pngBytes := buf.Bytes()

	var out bytes.Buffer
	out.Write([]byte{0, 0, 1, 0, 1, 0})
	out.WriteByte(16)
	out.WriteByte(16)
	out.WriteByte(0)
	out.WriteByte(0)
	_ = binary.Write(&out, binary.LittleEndian, uint16(1))
	_ = binary.Write(&out, binary.LittleEndian, uint16(32))
	_ = binary.Write(&out, binary.LittleEndian, uint32(len(pngBytes)))
	_ = binary.Write(&out, binary.LittleEndian, uint32(22))
	out.Write(pngBytes)
	return out.Bytes()
}

func buildTaskbarSummary(state apptelemetry.State) string {
	// Compact, single-line title suitable for Windows taskbar area
	return fmt.Sprintf(
		"CPU %.0f%% | MEM %.1fG | DL %.1fMbps | UL %.1fMbps",
		state.CPUPercent,
		bytesToGB(state.MemoryUsedBytes),
		bytesToMbps(state.NetworkInBytesPerSec),
		bytesToMbps(state.NetworkOutBytesPerSec),
	)
}

func buildTooltipSummary(state apptelemetry.State) string {
	return fmt.Sprintf(
		"%s | MEM %.1f/%.1f GB | GPUMEM %.1f/%.1f GB | LAT %s | LOSS %.1f%%",
		buildTaskbarSummary(state),
		bytesToGB(state.MemoryUsedBytes),
		bytesToGB(state.MemoryTotalBytes),
		bytesToGB(state.GPUMemoryUsedBytes),
		bytesToGB(state.GPUMemoryTotalBytes),
		state.Latency,
		state.PacketLossPercent,
	)
}

func bytesToMbps(value float64) float64 {
	// convert bytes/sec to megabits/sec
	return (value * 8) / (1024 * 1024)
}

func bytesToGB(value uint64) float64 {
	return float64(value) / (1024 * 1024 * 1024)
}
