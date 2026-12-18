package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	appconfig "usage_monitor/internal/app/config"
	apptelemetry "usage_monitor/internal/app/telemetry"
	infratelemetry "usage_monitor/internal/infra/telemetry"
	trayui "usage_monitor/internal/interfaces/windows/tray"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := appconfig.LoadOrCreate("")
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("starting usage_monitor: probe_target=%s poll_interval=%s config=%s created_default=%t", cfg.ProbeTarget, cfg.PollInterval, cfg.ConfigPath, cfg.CreatedDefaultConfig)

	if cfg.DamagedCopy != "" {
		log.Printf("config was damaged; kept it as %s and started with defaults", cfg.DamagedCopy)
	}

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
	collector := infratelemetry.NewCollector(prober, gpu)
	service := apptelemetry.NewService(collector, cfg.PollInterval)
	aggregator := apptelemetry.NewAggregator(apptelemetry.DefaultThresholds())
	app := trayui.New(service, aggregator)

	err = app.Run(ctx)
	log.Printf("usage_monitor stopped")

	if err != nil && !errorsIsContext(err) {
		log.Fatal(err)
	}
}

func errorsIsContext(err error) bool {
	return err == context.Canceled || err == context.DeadlineExceeded
}
