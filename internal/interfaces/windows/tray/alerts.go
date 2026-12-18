package tray

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"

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
		alerts, err := a.newAlerts(ctx, &seen)
		seen.interrupted = err != nil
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
	// interrupted means that the service did not answer the last time.
	interrupted bool
}

// newAlerts returns the alerts since the last call.
func (a *App) newAlerts(ctx context.Context, seen *alertPosition) ([]protocol.Alert, error) {
	if !seen.started || seen.interrupted {
		newest, err := a.options.Alerts(ctx, 0, 1)
		if err != nil {
			return nil, err
		}
		var id int64
		if len(newest) > 0 {
			id = newest[0].ID
		}
		// A lower ID than before means a new history, where IDs start over.
		if !seen.started {
			seen.last, seen.started = id, true
		} else if id < seen.last {
			seen.last = 0
		}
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
		return "First network use", printable(loud[0].Name) + "\n" + printable(loud[0].Path), true
	}

	var names []string
	for _, app := range loud[:min(len(loud), namesShown)] {
		names = append(names, printable(app.Name))
	}
	text = strings.Join(names, ", ")
	if more := len(loud) - namesShown; more > 0 {
		text += fmt.Sprintf(" and %d more", more)
	}
	return fmt.Sprintf("First network use by %d apps", len(loud)), text, true
}

// printable drops characters that could disguise a name. A program chooses its
// own name, and for example a right-to-left mark can make "exe.txt" out of
// "txt.exe".
func printable(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, text)
}
