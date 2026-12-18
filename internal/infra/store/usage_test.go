package store

import (
	"context"
	"errors"
	"math"
	"math/rand"
	"reflect"
	"testing"
	"time"

	"usage_monitor/internal/domain/traffic"
)

func wantUsage(t *testing.T, s *Store, from, to time.Time, want ...traffic.Usage) {
	t.Helper()
	got, err := s.UsageByApp(ctx, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("UsageByApp(%v, %v) = %v, want %v", from, to, got, want)
	}
}

func series(t *testing.T, s *Store, from, to time.Time, step time.Duration, app traffic.AppID) []traffic.Point {
	t.Helper()
	points, err := s.Series(ctx, from, to, step, app)
	if err != nil {
		t.Fatal(err)
	}
	return points
}

func wantReceived(t *testing.T, points []traffic.Point, want ...uint64) {
	t.Helper()
	got := make([]uint64, len(points))
	for i, p := range points {
		got[i] = p.Received
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("received per point = %v, want %v", got, want)
	}
}

func TestRecordAddsWithinAMinute(t *testing.T) {
	s := openNew(t)
	record(t, s, base, use(teams, 1, 2), use(chrome, 100, 10), use(teams, 1, 2))
	record(t, s, base.Add(30*time.Second), use(chrome, 5, 1))
	record(t, s, base.Add(time.Minute), use(chrome, 1000, 1000)) // outside the range

	wantUsage(t, s, base, base.Add(time.Minute), use(chrome, 105, 11), use(teams, 2, 4))
}

func TestRecordSkipsAppsWithoutTraffic(t *testing.T) {
	s := openNew(t)
	record(t, s, base, use(chrome, 0, 0), use(teams, 0, 1))
	wantUsage(t, s, base, base.Add(time.Minute), use(teams, 0, 1))
	if n := count(t, s, "app"); n != 1 {
		t.Errorf("%d apps stored, want 1", n)
	}
}

func TestRecordUpdatesNameAndPath(t *testing.T) {
	s := openNew(t)
	record(t, s, base, use(chrome, 1, 1))
	renamed := traffic.App{ID: chrome.ID, Name: "Google Chrome", Path: `C:\Chrome.exe`}
	record(t, s, base, use(renamed, 1, 1))
	wantUsage(t, s, base, base.Add(time.Minute), use(renamed, 2, 2))
}

func TestRecordIsAllOrNothing(t *testing.T) {
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	full := use(teams, math.MaxInt64, 0)

	for name, test := range map[string]struct {
		ctx   context.Context
		usage []traffic.Usage
	}{
		"cancelled":             {cancelled, []traffic.Usage{use(chrome, 1, 1)}},
		"amount too large":      {ctx, []traffic.Usage{use(chrome, 1, 1), use(teams, math.MaxInt64+1, 0)}},
		"sum would overflow":    {ctx, []traffic.Usage{use(chrome, 1, 1), use(teams, 1, 0)}},
		"app without an ID":     {ctx, []traffic.Usage{use(chrome, 1, 1), use(traffic.App{}, 1, 0)}},
		"overflow in hour only": {ctx, []traffic.Usage{use(chrome, 1, 1), use(teams, 0, 1), use(teams, 1, 0)}},
	} {
		t.Run(name, func(t *testing.T) {
			s := openNew(t)
			record(t, s, base, full)
			at := base
			if name == "overflow in hour only" {
				at = base.Add(time.Minute)
			}
			err := s.Record(test.ctx, at, test.usage)
			if err == nil {
				t.Fatal("Record succeeded")
			}
			if test.ctx == cancelled && !errors.Is(err, context.Canceled) {
				t.Errorf("Record = %v, want context.Canceled", err)
			}
			wantUsage(t, s, base, base.Add(time.Hour), full)
			if n := count(t, s, "usage_hour"); n != 1 {
				t.Errorf("%d hour rows, want 1", n)
			}
		})
	}
}

func TestTotalTooLargeIsAnError(t *testing.T) {
	s := openNew(t)
	record(t, s, base, use(chrome, math.MaxInt64, 0))
	record(t, s, base.Add(time.Hour), use(chrome, 1, 0))
	if usage, err := s.UsageByApp(ctx, base, base.Add(2*time.Hour)); err == nil {
		t.Errorf("UsageByApp = %v, want an error", usage)
	}
}

func TestHourAndMinuteDataMeetWithoutGapOrOverlap(t *testing.T) {
	s := openNew(t)
	// One byte, two bytes, four bytes... so that a total shows what was counted.
	// Prune keeps minutes from base on.
	for i, at := range []time.Duration{-2 * time.Hour, -61 * time.Minute, -time.Hour, -time.Minute, 0, time.Minute, 59 * time.Minute, time.Hour} {
		record(t, s, base.Add(at), use(chrome, 1<<i, 0))
	}
	check := func(when string) {
		t.Helper()
		t.Log(when)
		from, to := base.Add(-2*time.Hour), base.Add(2*time.Hour)
		wantUsage(t, s, from, to, use(chrome, 255, 0))
		wantUsage(t, s, from, base, use(chrome, 1+2+4+8, 0))
		wantUsage(t, s, base, to, use(chrome, 16+32+64+128, 0))
		wantReceived(t, series(t, s, from, to, time.Hour, ""), 1+2, 4+8, 16+32+64, 128)
	}

	check("before Prune")
	prune(t, s, base.Add(keepMinutes+59*time.Minute))
	if n := count(t, s, "usage_minute"); n != 4 {
		t.Fatalf("%d minutes left, want 4", n)
	}
	check("after Prune")
	// Traffic that arrives late for a pruned hour must not hide that hour.
	record(t, s, base.Add(-time.Minute), use(teams, 1, 0))
	wantUsage(t, s, base.Add(-time.Hour), base, use(chrome, 12, 0), use(teams, 1, 0))
}

func TestHourDataBelongsToTheRangeWhereTheHourStarts(t *testing.T) {
	s := openNew(t)
	record(t, s, base.Add(5*time.Minute), use(chrome, 1, 0))
	record(t, s, base.Add(65*time.Minute), use(chrome, 10, 0))
	prune(t, s, base.Add(keepMinutes+5*time.Hour))

	half := base.Add(30 * time.Minute)
	wantUsage(t, s, base, half, use(chrome, 1, 0))
	wantUsage(t, s, half, base.Add(90*time.Minute), use(chrome, 10, 0))

	// The same rule in a series: the whole hour is in the step where it starts.
	wantReceived(t, series(t, s, base, base.Add(2*time.Hour), 30*time.Minute, ""), 1, 0, 10, 0)
	wantReceived(t, series(t, s, half, base.Add(90*time.Minute), 20*time.Minute, ""), 0, 10, 0)
}

func TestMinutesAreUsedAgainAfterTheClockWasAhead(t *testing.T) {
	s := openNew(t)
	record(t, s, base, use(chrome, 1, 0))
	prune(t, s, base.Add(30*24*time.Hour)) // the clock is wrong, and the minute is gone
	record(t, s, base.Add(time.Minute), use(chrome, 2, 0))
	prune(t, s, base.Add(2*time.Minute)) // the clock is right again

	// This hour lost a minute, so only its total is known.
	next := base.Add(time.Hour)
	wantUsage(t, s, base, next, use(chrome, 3, 0))
	// The next hour is complete again, and shown per minute.
	record(t, s, next.Add(time.Minute), use(chrome, 4, 0))
	wantReceived(t, series(t, s, next, next.Add(3*time.Minute), time.Minute, ""), 0, 4, 0)
}

func TestSeriesHasEveryStep(t *testing.T) {
	s := openNew(t)
	record(t, s, base.Add(3*time.Minute), use(chrome, 7, 3), use(teams, 1, 1))

	from := base.Add(500 * time.Millisecond) // minute 3 is still in the third step
	points := series(t, s, from, base.Add(10*time.Minute), 90*time.Second, "")
	wantReceived(t, points, 0, 8, 0, 0, 0, 0, 0)
	if points[1].Sent != 4 {
		t.Errorf("sent = %d, want 4", points[1].Sent)
	}
	for i, p := range points {
		if want := from.Add(time.Duration(i) * 90 * time.Second); !p.Start.Equal(want) {
			t.Errorf("point %d starts at %v, want %v", i, p.Start, want)
		}
	}
}

func TestSeriesOfOneApp(t *testing.T) {
	s := openNew(t)
	record(t, s, base, use(chrome, 7, 3), use(teams, 1, 1))
	end := base.Add(2 * time.Minute)
	wantReceived(t, series(t, s, base, end, time.Minute, teams.ID), 1, 0)
	wantReceived(t, series(t, s, base, end, time.Minute, "never seen"), 0, 0)
}

func TestSeriesChecksItsRange(t *testing.T) {
	s := openNew(t)
	for name, test := range map[string]struct {
		to   time.Time
		step time.Duration
		ok   bool
	}{
		"most points":      {base.Add(maxPoints * time.Minute), time.Minute, true},
		"too many points":  {base.Add(maxPoints*time.Minute + time.Nanosecond), time.Minute, false},
		"beyond Duration":  {base.AddDate(2000, 0, 0), 30 * 24 * time.Hour, false},
		"step too short":   {base.Add(time.Hour), time.Minute - time.Second, false},
		"fraction in step": {base.Add(time.Hour), time.Minute + time.Millisecond, false},
		"empty range":      {base, time.Minute, false},
		"backward range":   {base.Add(-time.Hour), time.Minute, false},
	} {
		if _, err := s.Series(ctx, base, test.to, test.step, ""); (err == nil) != test.ok {
			t.Errorf("%s: error = %v, want ok = %v", name, err, test.ok)
		}
	}
}

func TestPruneKeepsWhatItShould(t *testing.T) {
	s := openNew(t)
	old := traffic.App{ID: "old", Name: "old"}
	warned := traffic.App{ID: "warned", Name: "warned"}
	const week, twoYears = 7 * 24 * time.Hour, 2 * 365 * 24 * time.Hour
	now := base.Add(twoYears)

	record(t, s, base.Add(-time.Minute), use(old, 1, 1), use(warned, 1, 1), use(chrome, 1, 1))
	record(t, s, base, use(chrome, 2, 2))
	record(t, s, now.Add(-week-time.Minute), use(teams, 4, 4))
	record(t, s, now.Add(-week), use(teams, 8, 8))
	alert, err := s.AddAlert(ctx, traffic.Alert{App: warned, At: base})
	if err != nil {
		t.Fatal(err)
	}

	for range 2 { // the second run has nothing to do
		prune(t, s, now)
		// The hour that ended two years ago is gone, the one that began then is not.
		wantUsage(t, s, base.Add(-time.Hour), now, use(teams, 12, 12), use(chrome, 2, 2))
		if n := count(t, s, "usage_minute"); n != 1 {
			t.Errorf("%d minutes left, want only the one from 7 days ago", n)
		}
		if n := count(t, s, "app"); n != 3 {
			t.Errorf("%d apps left, want chrome, teams and the one with an alert", n)
		}
		alerts, err := s.Alerts(ctx, 0, 10)
		if err != nil || !reflect.DeepEqual(alerts, []traffic.Alert{alert}) {
			t.Errorf("Alerts = %v, %v, want %v", alerts, err, alert)
		}
	}
}

// TestRandomUsageMatchesAModel compares the store with plain addition over 20
// days, with Prune running now and then as it would in the service.
func TestRandomUsageMatchesAModel(t *testing.T) {
	const days = 20
	rng := rand.New(rand.NewSource(1))
	s := openNew(t)
	apps := []traffic.App{chrome, teams, traffic.System(), {ID: traffic.UnknownApp, Name: "Unknown"}}

	type entry struct {
		at time.Time
		traffic.Usage
	}
	var model []entry
	sum := func(from, to time.Time, app traffic.AppID) (total traffic.Bytes) {
		for _, e := range model {
			if !e.at.Before(from) && e.at.Before(to) && (app == "" || e.App.ID == app) {
				total = total.Add(e.Bytes)
			}
		}
		return total
	}

	compare := func(from, to time.Time, step time.Duration) {
		t.Helper()
		usage, err := s.UsageByApp(ctx, from, to)
		if err != nil {
			t.Fatal(err)
		}
		got := make(map[traffic.AppID]traffic.Bytes)
		for i, u := range usage {
			got[u.App.ID] = u.Bytes
			if i > 0 && u.Total() > usage[i-1].Total() {
				t.Fatalf("usage is not sorted: %v", usage)
			}
		}
		for _, app := range apps {
			if want := sum(from, to, app.ID); got[app.ID] != want {
				t.Fatalf("UsageByApp(%v, %v): %s = %v, want %v", from, to, app.Name, got[app.ID], want)
			}
		}

		filter := append(apps, traffic.App{})[rng.Intn(len(apps)+1)].ID
		var total traffic.Bytes
		for _, p := range series(t, s, from, to, step, filter) {
			total = total.Add(p.Bytes)
			end := p.Start.Add(step)
			if end.After(to) {
				end = to
			}
			if want := sum(p.Start, end, filter); p.Bytes != want {
				t.Fatalf("Series(%v, %v, %v, %q) at %v = %v, want %v", from, to, step, filter, p.Start, p.Bytes, want)
			}
		}
		if want := sum(from, to, filter); total != want {
			t.Fatalf("Series(%v, %v, %v, %q) adds up to %v, want %v", from, to, step, filter, total, want)
		}
	}

	now := base
	for now.Before(base.Add(days * 24 * time.Hour)) {
		now = now.Add(time.Duration(1+rng.Intn(30)) * time.Minute)
		var usage []traffic.Usage
		for _, app := range apps {
			if rng.Intn(2) == 0 {
				u := use(app, uint64(rng.Int63n(1e9)), uint64(rng.Int63n(1e6)))
				usage = append(usage, u)
				model = append(model, entry{now, u})
			}
		}
		record(t, s, now, usage...)

		if rng.Intn(40) == 0 {
			prune(t, s, now)
		}
		if rng.Intn(10) == 0 {
			hours := int(now.Sub(base)/time.Hour) + 2
			from := rng.Intn(hours)
			to := from + 1 + rng.Intn(hours-from)
			compare(base.Add(time.Duration(from)*time.Hour), base.Add(time.Duration(to)*time.Hour),
				time.Duration(1+rng.Intn(30))*time.Hour)
		}
		if rng.Intn(10) == 0 {
			// The last 7 days are exact to the minute.
			from := now.Add(-time.Duration(rng.Intn(int(keepMinutes/time.Minute))) * time.Minute)
			to := from.Add(time.Duration(1+rng.Intn(3000)) * time.Minute)
			compare(from, to, time.Duration(1+rng.Intn(90))*time.Minute)
		}
	}
	if minutes, hours := count(t, s, "usage_minute"), count(t, s, "usage_hour"); minutes == len(model) || hours == 0 {
		t.Fatalf("%d of %d minutes left: the test never read hour data", minutes, len(model))
	}
}

func TestBusyWeekIsReadQuickly(t *testing.T) {
	const apps = 60
	s := openNew(t)
	minutes := int(keepMinutes / time.Minute)
	for _, statement := range []string{
		`WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?3)
		 INSERT INTO app (key, id, name, path) SELECT i, 'app' || i, 'app' || i, '' FROM n WHERE ?1 + ?2 > 0`,
		`WITH RECURSIVE n (i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < ?2 - 1)
		 INSERT INTO usage_minute SELECT ?1 + i * 60, app.key, app.key, 1 FROM n CROSS JOIN app WHERE ?3 > 0`,
		`INSERT INTO usage_hour SELECT minute - minute % 3600, app, sum(received), sum(sent)
		 FROM usage_minute WHERE ?1 + ?2 + ?3 > 0 GROUP BY 1, 2`,
	} {
		if _, err := s.db.Exec(statement, base.Unix(), minutes, apps); err != nil {
			t.Fatal(err)
		}
	}

	start := time.Now()
	usage, err := s.UsageByApp(ctx, base, base.Add(keepMinutes))
	if err != nil {
		t.Fatal(err)
	}
	took := time.Since(start)
	if len(usage) != apps || usage[0].Received != uint64(apps*minutes) || usage[0].Sent != uint64(minutes) {
		t.Errorf("got %d apps, largest %v", len(usage), usage[0])
	}

	start = time.Now()
	points := series(t, s, base, base.Add(keepMinutes), time.Hour, "")
	tookSeries := time.Since(start)
	if want := uint64(60 * apps * (apps + 1) / 2); len(points) != 7*24 || points[0].Received != want {
		t.Errorf("got %d points, first %v, want %d bytes", len(points), points[0], want)
	}

	start = time.Now()
	prune(t, s, base.Add(keepMinutes))
	idle := time.Since(start)
	start = time.Now()
	prune(t, s, base.Add(2*keepMinutes))
	t.Logf("%d minutes: UsageByApp %v, Series %v, idle Prune %v, Prune of everything %v",
		minutes*apps, took, tookSeries, idle, time.Since(start))
	if took > 2*time.Second || tookSeries > 2*time.Second {
		t.Error("reading a busy week takes more than 2 s")
	}
}
