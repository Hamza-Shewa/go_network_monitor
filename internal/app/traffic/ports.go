// Package traffic turns raw network events into per-app usage, history and
// alerts.
package traffic

import (
	"context"
	"errors"
	"time"

	"usage_monitor/internal/domain/traffic"
)

// ErrDamaged is returned by a Store that can no longer read its own data. Trying
// again does not help.
var ErrDamaged = errors.New("history database is damaged")

// FlowSource delivers the network transfers of every process.
type FlowSource interface {
	// Run calls handle for each transfer until ctx is cancelled, then returns
	// nil. Any earlier end is an error. handle is called from one goroutine at a
	// time and must return quickly.
	Run(ctx context.Context, handle func(traffic.Flow)) error
}

// ProcessNames finds the app behind a process ID.
type ProcessNames interface {
	// App returns traffic.UnknownApp when the process cannot be identified. It is
	// called for every transfer, so known processes must be answered from memory.
	App(processID uint32) traffic.App
}

// Store keeps usage and alerts. Times are stored in UTC.
type Store interface {
	// Record adds usage to the minute that starts at minute. Recording the same
	// minute again adds to it. It is all or nothing.
	Record(ctx context.Context, minute time.Time, usage []traffic.Usage) error

	// KnownApps returns the ID of every app that has an alert.
	KnownApps(ctx context.Context) ([]traffic.AppID, error)
	// AddAlert saves an alert and returns it with its ID. IDs only increase.
	AddAlert(ctx context.Context, alert traffic.Alert) (traffic.Alert, error)
	// InstalledAt returns when this store was first created.
	InstalledAt(ctx context.Context) (time.Time, error)

	// UsageByApp returns the totals per app in [from, to), largest first.
	UsageByApp(ctx context.Context, from, to time.Time) ([]traffic.Usage, error)
	// Series returns one point for each step in [from, to), including empty
	// ones. An empty app means all apps together.
	Series(ctx context.Context, from, to time.Time, step time.Duration, app traffic.AppID) ([]traffic.Point, error)
	// Alerts returns alerts with an ID above after, newest first.
	Alerts(ctx context.Context, after int64, limit int) ([]traffic.Alert, error)

	// Prune deletes detail that is older than the store keeps.
	Prune(ctx context.Context, now time.Time) error
}
