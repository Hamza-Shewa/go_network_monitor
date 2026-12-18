package tray

import (
	"context"
	"fmt"
	"strings"
	"time"

	"usage_monitor/internal/protocol"
)

const (
	alertInterval = 5 * time.Second
	alertLimit    = 100
	namesShown    = 3
)

// watchAlerts pops up a message when an app uses the network for the first
// time. Alerts that arrive together share one message.
func (a *App) watchAlerts(ctx context.Context) {
	ticker := time.NewTicker(alertInterval)
	defer ticker.Stop()

	seen := alertPosition{}
	for {
		// The window explains why the service does not answer. Nothing is lost: the
		// next round asks from the same position.
		alerts, _ := a.newAlerts(ctx, &seen)
		if title, text, ok := alertMessage(alerts); ok {
			a.icon.ShowMessage(title, text)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// alertPosition is how far the alerts were read.
type alertPosition struct {
	last int64
	// started is false until the alerts from before the tray were skipped.
	started bool
}

// newAlerts returns the alerts since the last call.
func (a *App) newAlerts(ctx context.Context, seen *alertPosition) ([]protocol.Alert, error) {
	// The newest alert is asked for every time, because the service may replace a
	// damaged history between two rounds. IDs then start over.
	newest, err := a.options.Alerts(ctx, 0, 1)
	if err != nil {
		return nil, err
	}
	var id int64
	if len(newest) > 0 {
		id = newest[0].ID
	}
	switch {
	case !seen.started:
		seen.last, seen.started = id, true
	case id < seen.last:
		seen.last = 0
	}
	if id == seen.last {
		return nil, nil
	}
	alerts, err := a.options.Alerts(ctx, seen.last, alertLimit)
	if err == nil && len(alerts) > 0 {
		seen.last = alerts[0].ID // newest first
	}
	return alerts, err
}

func alertMessage(alerts []protocol.Alert) (title, text string, ok bool) {
	var loud []protocol.App
	for _, alert := range alerts {
		if !alert.Silent {
			loud = append(loud, alert.App)
		}
	}
	switch len(loud) {
	case 0:
		return "", "", false
	case 1:
		return "First network use", loud[0].Name + "\n" + loud[0].Path, true
	}

	var names []string
	for _, app := range loud[:min(len(loud), namesShown)] {
		names = append(names, app.Name)
	}
	text = strings.Join(names, ", ")
	if more := len(loud) - namesShown; more > 0 {
		text += fmt.Sprintf(" and %d more", more)
	}
	return fmt.Sprintf("First network use by %d apps", len(loud)), text, true
}
