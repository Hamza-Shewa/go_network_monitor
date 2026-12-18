package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sys/windows"

	appconfig "usage_monitor/internal/app/config"
	apptelemetry "usage_monitor/internal/app/telemetry"
	"usage_monitor/internal/domain/telemetry"
	"usage_monitor/internal/infra/serviceclient"
	infratelemetry "usage_monitor/internal/infra/telemetry"
	"usage_monitor/internal/infra/winsvc"
	"usage_monitor/internal/interfaces/windows/tray"
	"usage_monitor/internal/interfaces/windows/window"
	"usage_monitor/internal/protocol"
)

const demoPipe = `\\.\pipe\usage_monitor_demo`

// trayOrWindow runs the tray. When it already runs, starting the app again shows
// its window.
func trayOrWindow(ctx context.Context, demo bool, tray func(context.Context) error) error {
	first, release, err := onlyInstance(instanceName("tray", demo))
	if err != nil {
		return err
	}
	defer release()
	if !first {
		return runWindow(ctx, "graph", demo)
	}
	return tray(ctx)
}

func runTray(ctx context.Context, demo bool) error {
	sampler, err := newSampler(ctx)
	if err != nil {
		return err
	}
	defer sampler.close()

	options := tray.Options{
		Alerts:         serviceclient.New(protocol.PipeName).Alerts,
		ServiceState:   serviceState,
		OpenWindow:     func(tab string) { openWindow(tab, demo) },
		InstallService: func() { go runElevated("install") },
		RemoveService:  func() { go runElevated("uninstall") },
	}
	if demo {
		options.Alerts = serviceclient.NewUnchecked(demoPipe).Alerts
		options.ServiceState = func() tray.ServiceState { return tray.ServiceUnknown }
	}
	aggregator := apptelemetry.NewAggregator(apptelemetry.DefaultThresholds().ForPollInterval(sampler.pollInterval))
	if err := tray.New(sampler, aggregator, options).Run(ctx); err != nil {
		return err
	}
	log.Printf("stopped")
	return nil
}

// sampler measures this machine.
type sampler struct {
	*apptelemetry.Service
	pollInterval time.Duration
	close        func()
}

// newSampler reads the config and starts everything that measures this machine.
func newSampler(ctx context.Context) (*sampler, error) {
	cfg, err := appconfig.LoadOrCreate("")
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	if cfg.DamagedCopy != "" {
		log.Printf("config was damaged; kept it as %s and started with defaults", cfg.DamagedCopy)
	}
	log.Printf("starting: probe_target=%s poll_interval=%s config=%s", cfg.ProbeTarget, cfg.PollInterval, cfg.ConfigPath)

	prober, err := infratelemetry.NewProber(cfg.ProbeTarget)
	if err != nil {
		log.Printf("latency checks are off: %v", err)
	} else {
		go prober.Run(ctx)
	}
	closeSampler := func() {}
	gpu, err := infratelemetry.NewGPUReader()
	if err != nil {
		log.Printf("gpu readings are off: %v", err)
	} else {
		closeSampler = gpu.Close
	}
	return &sampler{
		Service:      apptelemetry.NewService(infratelemetry.NewCollector(prober, gpu), cfg.PollInterval),
		pollInterval: cfg.PollInterval,
		close:        closeSampler,
	}, nil
}

// windowTitle also keeps the demo's window apart from the real one.
func windowTitle(demo bool) string {
	if demo {
		return window.DefaultTitle + " (demo)"
	}
	return window.DefaultTitle
}

func runWindow(ctx context.Context, tab string, demo bool) error {
	first, release, err := onlyInstance(instanceName("window", demo))
	if err != nil {
		return err
	}
	defer release()
	if !first {
		return showOpenWindow(ctx, windowTitle(demo), tab)
	}

	folder, err := userFolder()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sampler, err := newSampler(ctx)
	if err != nil {
		return err
	}

	var latest atomic.Pointer[telemetry.MetricSample]
	sampling := make(chan struct{})
	go func() {
		defer close(sampling)
		_ = sampler.Run(ctx, func(sample telemetry.MetricSample) { latest.Store(&sample) }, func(err error) {
			latest.Store(nil) // rather nothing than old numbers
		})
	}()
	// Wait for the last reading before closing what it reads from.
	defer func() {
		cancel()
		<-sampling
		sampler.close()
	}()

	client := serviceclient.New(protocol.PipeName)
	if demo {
		client = serviceclient.NewUnchecked(demoPipe)
	}
	err = window.Run(ctx, window.Options{
		API: serviceAPI{client},
		System: func() (telemetry.MetricSample, bool) {
			sample := latest.Load()
			if sample == nil {
				return telemetry.MetricSample{}, false
			}
			return *sample, true
		},
		Title:    windowTitle(demo),
		StartTab: tab,
		DataDir:  filepath.Join(folder, "webview2"),
	})
	if errors.Is(err, window.ErrRuntimeMissing) {
		showMessage("The window needs the Microsoft Edge WebView2 Runtime, which is not installed.\n\nGet it from https://developer.microsoft.com/microsoft-edge/webview2/", windows.MB_ICONWARNING)
	}
	return err
}

// showOpenWindow waits a little, because the window may just be opening.
func showOpenWindow(ctx context.Context, title, tab string) error {
	for range 50 {
		if window.Show(title, tab) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(100 * time.Millisecond):
		}
	}
	return errors.New("the window is already open but does not react")
}

// serviceAPI tells the page apart whether the service is missing or stopped.
type serviceAPI struct{ *serviceclient.Client }

func (a serviceAPI) Get(ctx context.Context, pathAndQuery string) (json.RawMessage, error) {
	body, err := a.Client.Get(ctx, pathAndQuery)
	if errors.Is(err, serviceclient.ErrNotRunning) {
		if state, stateErr := winsvc.Query(); stateErr == nil && state == winsvc.NotInstalled {
			return nil, window.ErrServiceNotInstalled
		}
	}
	return body, err
}

func serviceState() tray.ServiceState {
	state, err := winsvc.Query()
	if err != nil {
		log.Printf("ask about the service: %v", err)
		return tray.ServiceUnknown
	}
	switch state {
	case winsvc.Running:
		return tray.ServiceRunning
	case winsvc.Stopped:
		return tray.ServiceStopped
	}
	return tray.ServiceNotInstalled
}

// openWindow shows the window in a process of its own, so that a crash in the
// browser part cannot take the tray down.
func openWindow(tab string, demo bool) {
	program, err := os.Executable()
	if err != nil {
		log.Printf("open window: %v", err)
		return
	}
	args := []string{"window", "-tab", tab}
	if demo {
		args = append(args, "-demo")
	}
	command := exec.Command(program, args...)
	if err := command.Start(); err != nil {
		log.Printf("open window: %v", err)
		return
	}
	go func() {
		if err := command.Wait(); err != nil {
			log.Printf("window ended: %v (see window.log)", err)
		}
	}()
}

func instanceName(mode string, demo bool) string {
	name := "usage_monitor_" + mode
	if demo {
		name += "_demo"
	}
	return name
}

// onlyInstance reports whether this is the first process to ask for name in
// this user's session.
func onlyInstance(name string) (first bool, release func(), err error) {
	text, err := windows.UTF16PtrFromString(`Local\` + strings.ReplaceAll(name, `\`, "_"))
	if err != nil {
		return false, nil, err
	}
	handle, err := windows.CreateMutex(nil, false, text)
	exists := errors.Is(err, windows.ERROR_ALREADY_EXISTS)
	if err != nil && !exists {
		return false, nil, fmt.Errorf("check for a running instance: %w", err)
	}
	return !exists, func() { windows.CloseHandle(handle) }, nil
}
