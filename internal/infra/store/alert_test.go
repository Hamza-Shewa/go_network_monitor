package store

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"usage_monitor/internal/domain/traffic"
)

func addAlert(t *testing.T, s *Store, alert traffic.Alert) traffic.Alert {
	t.Helper()
	saved, err := s.AddAlert(ctx, alert)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func TestSecondAlertForAnAppReturnsTheFirst(t *testing.T) {
	s := openNew(t)
	local := time.FixedZone("UTC+2", 2*60*60)
	first := addAlert(t, s, traffic.Alert{App: chrome, At: base.In(local), Silent: true})
	want := traffic.Alert{ID: first.ID, App: chrome, At: base, Silent: true}
	if first.ID < 1 || !reflect.DeepEqual(first, want) {
		t.Fatalf("AddAlert = %+v, want %+v", first, want)
	}

	renamed := chrome
	renamed.Name = "other"
	second := addAlert(t, s, traffic.Alert{App: renamed, At: base.Add(time.Hour)})
	if !reflect.DeepEqual(second, want) {
		t.Errorf("second AddAlert = %+v, want %+v", second, want)
	}
	alerts, err := s.Alerts(ctx, 0, 10)
	if err != nil || !reflect.DeepEqual(alerts, []traffic.Alert{want}) {
		t.Errorf("Alerts = %+v, %v, want only %+v", alerts, err, want)
	}
}

func TestAlertsAreNewestFirst(t *testing.T) {
	s := openNew(t)
	var ids []int64
	for i := range 5 {
		// Times run backwards: the order is by ID, not by time.
		app := traffic.App{ID: traffic.AppID(fmt.Sprint("app", i))}
		ids = append(ids, addAlert(t, s, traffic.Alert{App: app, At: base.Add(-time.Duration(i) * time.Hour)}).ID)
	}
	for _, test := range []struct {
		after int64
		limit int
		want  []int64
	}{
		{0, 10, []int64{ids[4], ids[3], ids[2], ids[1], ids[0]}},
		{0, 2, []int64{ids[4], ids[3]}},
		{ids[2], 10, []int64{ids[4], ids[3]}},
		{ids[4], 10, nil},
		{0, 0, nil},
		{0, -1, nil},
	} {
		alerts, err := s.Alerts(ctx, test.after, test.limit)
		if err != nil {
			t.Fatal(err)
		}
		var got []int64
		for _, a := range alerts {
			got = append(got, a.ID)
		}
		if !reflect.DeepEqual(got, test.want) {
			t.Errorf("Alerts(%d, %d) = %v, want %v", test.after, test.limit, got, test.want)
		}
	}
}

func TestKnownAppsAreThoseWithAnAlert(t *testing.T) {
	s := openNew(t)
	record(t, s, base, use(chrome, 1, 1), use(teams, 1, 1))
	addAlert(t, s, traffic.Alert{App: teams, At: base})
	addAlert(t, s, traffic.Alert{App: traffic.System(), At: base})

	ids, err := s.KnownApps(ctx)
	if want := []traffic.AppID{teams.ID, traffic.SystemApp}; err != nil || !reflect.DeepEqual(ids, want) {
		t.Errorf("KnownApps = %v, %v, want %v", ids, err, want)
	}
}

func TestAlertNeedsAnApp(t *testing.T) {
	if _, err := openNew(t).AddAlert(ctx, traffic.Alert{At: base}); err == nil {
		t.Error("AddAlert accepted an app without an ID")
	}
}
