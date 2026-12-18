package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"time"

	"github.com/Microsoft/go-winio"

	"usage_monitor/internal/domain/traffic"
	"usage_monitor/internal/infra/store"
)

// demoApps move made-up amounts of data. Only the traffic is made up: recording,
// history and the pipe are the real ones.
var demoApps = []struct {
	app      traffic.App
	received float64 // average bytes per second while active
	sent     float64
	active   float64 // share of the time
	delay    time.Duration
}{
	{app: demoApp("Google Chrome", `C:\Program Files\Google\Chrome\Application\chrome.exe`), received: 900e3, sent: 60e3, active: 0.7},
	{app: demoApp("Microsoft Teams", `C:\Program Files\WindowsApps\MSTeams\ms-teams.exe`), received: 180e3, sent: 160e3, active: 0.4},
	{app: demoApp("Steam", `C:\Program Files (x86)\Steam\steam.exe`), received: 6e6, sent: 90e3, active: 0.08},
	{app: demoApp("Microsoft OneDrive", `C:\Program Files\Microsoft OneDrive\OneDrive.exe`), received: 30e3, sent: 400e3, active: 0.15},
	{app: demoApp("Host Process for Windows Services", `C:\Windows\System32\svchost.exe`), received: 25e3, sent: 4e3, active: 0.5},
	{app: traffic.System(), received: 3e3, sent: 3e3, active: 0.9},
	{app: demoApp("Unfamiliar Tool", `C:\Users\demo\Downloads\tool.exe`), received: 20e3, sent: 50e3, active: 0.6, delay: 20 * time.Second},
}

func demoApp(name, path string) traffic.App {
	app := traffic.AppFromPath(path)
	app.Name = name
	return app
}

type demoTraffic struct{}

func (demoTraffic) App(index uint32) traffic.App { return demoApps[index].app }

func (demoTraffic) Run(ctx context.Context, handle func(traffic.Flow)) error {
	const steps = 10 // per second
	started := time.Now()
	ticker := time.NewTicker(time.Second / steps)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		seconds := time.Since(started).Seconds()
		for i, a := range demoApps {
			if time.Since(started) < a.delay {
				continue
			}
			// Each app swells and fades at its own pace.
			level := 1 + math.Sin(seconds/(5+float64(i)*3)+float64(i))
			if rand.Float64() > a.active {
				continue
			}
			handle(traffic.Flow{ProcessID: uint32(i), Bytes: traffic.Bytes{
				Received: uint64(a.received * level * rand.Float64() * 2 / steps),
				Sent:     uint64(a.sent * level * rand.Float64() * 2 / steps),
			}})
		}
	}
}

// fillDemoHistory records 30 days with a daily rhythm. The last app stays out of
// it, so that it raises an alert.
func fillDemoHistory(ctx context.Context, history *store.Store, now time.Time) error {
	random := rand.New(rand.NewPCG(1, 2))
	known := demoApps[:len(demoApps)-1]
	for i, a := range known {
		if a.app.ID == traffic.SystemApp {
			continue
		}
		if _, err := history.AddAlert(ctx, traffic.Alert{App: a.app, At: now.AddDate(0, 0, -30).Add(time.Duration(i) * time.Minute), Silent: i < 3}); err != nil {
			return err
		}
	}
	const step = 10 * time.Minute
	for at := now.AddDate(0, 0, -30).Truncate(step); at.Before(now); at = at.Add(step) {
		hour := at.Local().Hour()
		awake := 0.05
		if hour >= 8 && hour < 23 {
			awake = 1
		}
		var usage []traffic.Usage
		for _, a := range known {
			if random.Float64() > a.active {
				continue
			}
			amount := awake * random.ExpFloat64() * step.Seconds() * 0.3
			usage = append(usage, traffic.Usage{App: a.app, Bytes: traffic.Bytes{Received: uint64(a.received * amount), Sent: uint64(a.sent * amount)}})
		}
		if err := history.Record(ctx, at, usage); err != nil {
			return err
		}
	}
	return nil
}

func runDemo(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	folder, err := os.MkdirTemp("", "usage_monitor_demo")
	if err != nil {
		return fmt.Errorf("create demo folder: %w", err)
	}
	defer os.RemoveAll(folder)
	// An install time in the past, so that the demo is not still learning.
	clock := func() time.Time { return time.Now().AddDate(0, 0, -30) }
	history, err := store.Open(ctx, filepath.Join(folder, "history.db"), clock)
	if err != nil {
		return err
	}
	if err := history.Close(); err != nil {
		return err
	}
	if history, err = store.Open(ctx, filepath.Join(folder, "history.db"), time.Now); err != nil {
		return err
	}
	defer history.Close()
	if err := fillDemoHistory(ctx, history, time.Now()); err != nil {
		return fmt.Errorf("fill demo history: %w", err)
	}

	listener, err := winio.ListenPipe(demoPipe, nil)
	if err != nil {
		return fmt.Errorf("start demo pipe: %w", err)
	}
	ready := make(chan struct{})
	ended := make(chan error, 1)
	go func() {
		ended <- runBackend(ctx, demoTraffic{}, demoTraffic{}, history, listener, func() { close(ready) })
	}()
	select {
	case err := <-ended:
		return err
	case <-ready:
	}
	err = runTray(ctx, true)
	cancel()
	return errors.Join(err, <-ended)
}
