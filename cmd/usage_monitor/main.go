// Command usage_monitor shows live network and system usage in the Windows
// notification area.
package main

import (
	"context"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	appconfig "usage_monitor/internal/app/config"
	apptelemetry "usage_monitor/internal/app/telemetry"
	"usage_monitor/internal/infra/logfile"
	infratelemetry "usage_monitor/internal/infra/telemetry"
	"usage_monitor/internal/interfaces/windows/tray"
)

const maxLogBytes = 1 << 20

func main() {
	closeLog := logToFile()
	err := run()
	if err != nil {
		log.Printf("usage_monitor failed: %v", err)
	}
	closeLog()
	if err != nil {
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := appconfig.LoadOrCreate("")
	if err != nil {
		return err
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
	gpu, err := infratelemetry.NewGPUReader()
	if err != nil {
		log.Printf("gpu readings are off: %v", err)
	} else {
		defer gpu.Close()
	}

	service := apptelemetry.NewService(infratelemetry.NewCollector(prober, gpu), cfg.PollInterval)
	aggregator := apptelemetry.NewAggregator(apptelemetry.DefaultThresholds())
	if err := tray.New(service, aggregator).Run(ctx); err != nil {
		return err
	}
	log.Printf("stopped")
	return nil
}

// logToFile also writes the log to a file, because the released app has no
// console. Without a usable folder the log only goes to stderr.
func logToFile() (closeLog func()) {
	dir, err := os.UserCacheDir()
	if err != nil {
		log.Printf("no log file: %v", err)
		return func() {}
	}
	file, err := logfile.Open(filepath.Join(dir, "usage_monitor", "usage_monitor.log"), maxLogBytes)
	if err != nil {
		log.Printf("no log file: %v", err)
		return func() {}
	}
	// The file comes first: without a console, writing to stderr fails.
	log.SetOutput(io.MultiWriter(file, os.Stderr))
	return func() {
		log.SetOutput(os.Stderr)
		file.Close()
	}
}
