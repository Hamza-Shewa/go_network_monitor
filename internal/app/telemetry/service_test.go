package telemetry

import (
	"context"
	"errors"
	"testing"
	"time"

	"usage_monitor/internal/domain/telemetry"
)

type stubSource struct {
	collect func(context.Context) (telemetry.MetricSample, error)
}

func (s stubSource) Collect(ctx context.Context) (telemetry.MetricSample, error) {
	return s.collect(ctx)
}

func TestRunReportsCollectErrorsAndContinues(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var handled int
	var reported []error
	service := NewService(stubSource{collect: func(context.Context) (telemetry.MetricSample, error) {
		if len(reported) == 0 {
			return telemetry.MetricSample{}, errors.New("temporary failure")
		}
		return telemetry.MetricSample{Timestamp: time.Now()}, nil
	}}, 10*time.Millisecond)

	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()

	err := service.Run(ctx, func(sample telemetry.MetricSample) {
		handled++
	}, func(err error) {
		reported = append(reported, err)
	})

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want context.Canceled", err)
	}
	if len(reported) == 0 {
		t.Fatal("expected collect error to be reported")
	}
	if handled == 0 {
		t.Fatal("expected at least one successful sample to be handled after error")
	}
}

func TestRunStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	service := NewService(stubSource{collect: func(context.Context) (telemetry.MetricSample, error) {
		return telemetry.MetricSample{Timestamp: time.Now()}, nil
	}}, 10*time.Millisecond)

	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()

	err := service.Run(ctx, func(sample telemetry.MetricSample) {}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want context.Canceled", err)
	}
}
