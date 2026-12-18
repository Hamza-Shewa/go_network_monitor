package tray

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	apptelemetry "usage_monitor/internal/app/telemetry"
	"usage_monitor/internal/domain/telemetry"
	"usage_monitor/internal/protocol"
)

func alert(id int64, name string) protocol.Alert {
	return protocol.Alert{ID: id, App: protocol.App{Name: name, Path: `C:\` + name + ".exe"}}
}

// alertFeed answers like the service: newest first, only above after.
type alertFeed struct {
	alerts []protocol.Alert
	fail   error
}

func (f *alertFeed) get(_ context.Context, after int64, limit int) ([]protocol.Alert, error) {
	if f.fail != nil {
		return nil, f.fail
	}
	var newer []protocol.Alert
	for i := len(f.alerts) - 1; i >= 0 && len(newer) < limit; i-- {
		if f.alerts[i].ID > after {
			newer = append(newer, f.alerts[i])
		}
	}
	return newer, nil
}

func runWithAlerts(t *testing.T, feed *alertFeed) *fakeIcon {
	app, icon := testApp(collectorFunc(func(ctx context.Context, _ func(telemetry.MetricSample), _ apptelemetry.ErrorReporter) error {
		<-ctx.Done()
		return ctx.Err()
	}))
	app.options.Alerts = feed.get
	go app.Run(t.Context())
	synctest.Wait()
	return icon
}

func TestOnlyNewAlertsPopUpOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		feed := &alertFeed{alerts: []protocol.Alert{alert(1, "Old")}}
		icon := runWithAlerts(t, feed)
		time.Sleep(12 * time.Second)
		if len(icon.messages) != 0 {
			t.Fatalf("old alerts popped up: %q", icon.messages)
		}

		feed.alerts = append(feed.alerts, alert(2, "Tool"))
		time.Sleep(12 * time.Second)
		if want := "First network use: Tool\nC:\\Tool.exe"; len(icon.messages) != 1 || icon.messages[0] != want {
			t.Fatalf("messages = %q, want one: %q", icon.messages, want)
		}
	})
}

func TestAlertsTogetherShareOneMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		feed := &alertFeed{}
		icon := runWithAlerts(t, feed)
		silent := alert(5, "Quiet")
		silent.Silent = true
		feed.alerts = []protocol.Alert{alert(1, "A"), alert(2, "B"), alert(3, "C"), alert(4, "D"), silent}
		time.Sleep(12 * time.Second)
		if want := "First network use by 4 apps: D, C, B and 1 more"; len(icon.messages) != 1 || icon.messages[0] != want {
			t.Fatalf("messages = %q, want one: %q", icon.messages, want)
		}
	})
}

func TestAlertsContinueWhenTheServiceReturnsWithNewHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		feed := &alertFeed{alerts: []protocol.Alert{alert(50, "Old")}}
		icon := runWithAlerts(t, feed)
		feed.fail = errors.New("not running")
		time.Sleep(6 * time.Second)
		feed.fail, feed.alerts = nil, nil // IDs start over
		time.Sleep(6 * time.Second)
		feed.alerts = []protocol.Alert{alert(1, "Tool")}
		time.Sleep(6 * time.Second)
		if len(icon.messages) != 1 {
			t.Fatalf("messages = %q, want one for the new history", icon.messages)
		}
	})
}

func TestAlertsDuringAnOutageAreNotLost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		feed := &alertFeed{alerts: []protocol.Alert{alert(50, "Old")}}
		icon := runWithAlerts(t, feed)
		feed.fail = errors.New("timeout")
		time.Sleep(6 * time.Second)
		feed.fail = nil
		feed.alerts = append(feed.alerts, alert(51, "Tool"))
		time.Sleep(12 * time.Second)
		if want := "First network use: Tool\nC:\\Tool.exe"; len(icon.messages) != 1 || icon.messages[0] != want {
			t.Fatalf("messages = %q, want one: %q", icon.messages, want)
		}
	})
}

func TestAlertsCreatedWhileTheServiceStartsAfterTheTray(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		feed := &alertFeed{fail: errors.New("not running")}
		icon := runWithAlerts(t, feed)
		time.Sleep(12 * time.Second)
		feed.fail, feed.alerts = nil, []protocol.Alert{alert(1, "Old")}
		time.Sleep(12 * time.Second)
		if len(icon.messages) != 0 {
			t.Fatalf("messages = %q, want none for alerts from before", icon.messages)
		}
	})
}

func TestMenuOffersWhatFitsTheService(t *testing.T) {
	tests := map[ServiceState]struct{ has, hasNot string }{
		ServiceNotInstalled: {"Install background service...", "Remove background service..."},
		ServiceStopped:      {"Repair background service...", "Install background service..."},
		ServiceRunning:      {"Repair background service...", "Install background service..."},
		ServiceUnknown:      {"Quit", "background service"},
	}
	for state, want := range tests {
		app, _ := testApp(nil)
		app.options.ServiceState = func() ServiceState { return state }
		app.options.InstallService = func() {}
		app.options.RemoveService = func() {}
		if text := menuText(app); !strings.Contains(text, want.has) || strings.Contains(text, want.hasNot) {
			t.Errorf("state %d, want %q and not %q:\n%s", state, want.has, want.hasNot, text)
		}
	}
}

func TestMenuOpensTheWindow(t *testing.T) {
	app, _ := testApp(nil)
	opened := ""
	app.options.OpenWindow = func(tab string) { opened = tab }
	clickMenu(t, app, "Open Usage Monitor")
	if opened != "graph" {
		t.Fatalf("opened %q", opened)
	}
}

func TestAlertsContinueWhenHistoryIsReplacedBetweenTwoChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		feed := &alertFeed{alerts: []protocol.Alert{alert(50, "Old")}}
		icon := runWithAlerts(t, feed)
		time.Sleep(6 * time.Second)
		// The service replaces a damaged history faster than the tray asks.
		feed.alerts = []protocol.Alert{alert(1, "Tool")}
		time.Sleep(12 * time.Second)
		if want := "First network use: Tool\nC:\\Tool.exe"; len(icon.messages) != 1 || icon.messages[0] != want {
			t.Fatalf("messages = %q, want one: %q", icon.messages, want)
		}
	})
}
