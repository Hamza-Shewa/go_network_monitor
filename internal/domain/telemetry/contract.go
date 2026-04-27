package telemetry

import "context"

type Source interface {
	Collect(ctx context.Context) (MetricSample, error)
}
