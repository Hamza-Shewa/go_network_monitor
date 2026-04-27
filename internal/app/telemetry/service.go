package telemetry

import (
	"context"
	"errors"
	"time"

	"usage_monitor/internal/domain/telemetry"
)

type ErrorReporter func(error)

type Service struct {
	source   telemetry.Source
	interval time.Duration
}

func NewService(source telemetry.Source, interval time.Duration) *Service {
	if interval <= 0 {
		interval = time.Second
	}

	return &Service{source: source, interval: interval}
}

func (s *Service) Run(ctx context.Context, handle func(telemetry.MetricSample), report ErrorReporter) error {
	if s.source == nil {
		return errors.New("telemetry source is nil")
	}
	if handle == nil {
		return errors.New("sample handler is nil")
	}

	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()

	if err := s.collectAndHandle(ctx, handle, report); err != nil {
		return err
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := s.collectAndHandle(ctx, handle, report); err != nil {
				return err
			}
		}
	}
}

func (s *Service) collectAndHandle(ctx context.Context, handle func(telemetry.MetricSample), report ErrorReporter) error {
	sample, err := s.source.Collect(ctx)
	if err != nil {
		if report != nil {
			report(err)
		}

		return nil
	}

	handle(sample)
	return nil
}
