package traffic

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"usage_monitor/internal/domain/traffic"
)

// memoryStore keeps minutes in memory and can be told to fail.
type memoryStore struct {
	mu        sync.Mutex
	installed time.Time
	minutes   map[time.Time]usageByApp
	alerts    []traffic.Alert
	fail      error
	failRead  error
	delay     time.Duration // of each Record
	prunes    int
}

func (s *memoryStore) Record(ctx context.Context, minute time.Time, usage []traffic.Usage) error {
	s.mu.Lock()
	delay := s.delay
	s.mu.Unlock()
	time.Sleep(delay)

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := cmpErr(ctx.Err(), s.fail); err != nil {
		return err
	}
	if s.minutes[minute] == nil {
		s.minutes[minute] = usageByApp{}
	}
	for _, u := range usage {
		s.minutes[minute].add(u.App, u.Bytes)
	}
	return nil
}

func (s *memoryStore) total() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	var total uint64
	for _, usage := range s.minutes {
		for _, u := range usage {
			total += u.Total()
		}
	}
	return total
}

func cmpErr(errs ...error) error { return errors.Join(errs...) }

func (s *memoryStore) KnownApps(context.Context) ([]traffic.AppID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []traffic.AppID
	for _, a := range s.alerts {
		ids = append(ids, a.App.ID)
	}
	return ids, nil
}

func (s *memoryStore) AddAlert(_ context.Context, alert traffic.Alert) (traffic.Alert, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return traffic.Alert{}, s.fail
	}
	alert.ID = int64(len(s.alerts) + 1)
	s.alerts = append(s.alerts, alert)
	return alert, nil
}

func (s *memoryStore) InstalledAt(context.Context) (time.Time, error) { return s.installed, nil }

func (s *memoryStore) UsageByApp(_ context.Context, from, to time.Time) ([]traffic.Usage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := usageByApp{}
	for minute, usage := range s.minutes {
		if !minute.Before(from) && minute.Before(to) {
			for _, u := range usage {
				total.add(u.App, u.Bytes)
			}
		}
	}
	return total.sorted(), nil
}

func (s *memoryStore) Series(_ context.Context, from, to time.Time, step time.Duration, app traffic.AppID) ([]traffic.Point, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failRead != nil {
		return nil, s.failRead
	}
	var points []traffic.Point
	for start := from; start.Before(to); start = start.Add(step) {
		point := traffic.Point{Start: start}
		for minute, usage := range s.minutes {
			if !minute.Before(start) && minute.Before(start.Add(step)) {
				for id, u := range usage {
					if app == "" || app == id {
						point.Bytes = point.Bytes.Add(u.Bytes)
					}
				}
			}
		}
		points = append(points, point)
	}
	return points, nil
}

func (s *memoryStore) Alerts(context.Context, int64, int) ([]traffic.Alert, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.alerts), nil
}

func (s *memoryStore) Prune(context.Context, time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prunes++
	return nil
}

func (s *memoryStore) setFail(err error) { s.mu.Lock(); s.fail = err; s.mu.Unlock() }

// fakeSource passes on the flows sent to it, and fails when told to.
type fakeSource struct {
	flows chan traffic.Flow
	fail  chan error
	runs  int
}

func (s *fakeSource) Run(ctx context.Context, handle func(traffic.Flow)) error {
	s.runs++
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-s.fail:
			return err
		case flow := <-s.flows:
			handle(flow)
		}
	}
}

type namesFunc func(uint32) traffic.App

func (f namesFunc) App(pid uint32) traffic.App { return f(pid) }

var (
	browser = traffic.AppFromPath(`C:\browser.exe`)
	mail    = traffic.AppFromPath(`C:\mail.exe`)
)

func testNames(pid uint32) traffic.App {
	switch pid {
	case 4:
		return traffic.System()
	case 10, 11: // two processes of one app
		return browser
	case 20:
		return mail
	}
	return traffic.AppFromPath("")
}

type fixture struct {
	*Recorder
	t      *testing.T
	store  *memoryStore
	source *fakeSource
	stop   func() error
}

// start runs a recorder on fake time, from the start of a minute. installedAgo
// is how long ago the service was first installed.
func start(t *testing.T, installedAgo time.Duration, known ...traffic.App) *fixture {
	t.Helper()
	store := &memoryStore{installed: time.Now().Add(-installedAgo), minutes: map[time.Time]usageByApp{}}
	for _, app := range known {
		store.AddAlert(t.Context(), traffic.Alert{App: app})
	}
	source := &fakeSource{flows: make(chan traffic.Flow), fail: make(chan error)}
	r, err := NewRecorder(t.Context(), source, namesFunc(testNames), store, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	stop := func() error { cancel(); return <-done }
	return &fixture{Recorder: r, t: t, store: store, source: source, stop: stop}
}

func (f *fixture) send(pid uint32, received, sent uint64) {
	f.source.flows <- traffic.Flow{ProcessID: pid, Bytes: traffic.Bytes{Received: received, Sent: sent}}
	synctest.Wait()
}

func (f *fixture) usage(app traffic.App) traffic.Bytes {
	f.t.Helper()
	list, err := f.UsageByApp(f.t.Context(), time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	if err != nil {
		f.t.Fatal(err)
	}
	for _, u := range list {
		if u.App.ID == app.ID {
			return u.Bytes
		}
	}
	return traffic.Bytes{}
}

func TestUsageIsAddedPerAppAndCountedOnceAcrossSaves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, time.Hour)
		f.send(10, 1000, 100)
		f.send(11, 500, 50) // same app, other process
		f.send(20, 7, 3)

		want := traffic.Bytes{Received: 1500, Sent: 150}
		if got := f.usage(browser); got != want {
			t.Fatalf("before saving: %+v, want %+v", got, want)
		}
		time.Sleep(90 * time.Second) // the minute is saved now
		if len(f.store.minutes) != 1 {
			t.Fatalf("saved %d minutes, want 1", len(f.store.minutes))
		}
		if got := f.usage(browser); got != want {
			t.Fatalf("after saving: %+v, want %+v", got, want)
		}
		f.send(10, 1, 1)
		if got := f.usage(browser); got != want.Add(traffic.Bytes{Received: 1, Sent: 1}) {
			t.Fatalf("saved and unsaved together: %+v", got)
		}

		from := time.Now().Truncate(time.Minute).Add(-time.Minute)
		points, err := f.Series(t.Context(), from, from.Add(3*time.Minute), time.Minute, browser.ID)
		if err != nil {
			t.Fatal(err)
		}
		if points[0].Received != 1500 || points[1].Received != 1 || points[2].Received != 0 {
			t.Fatalf("series = %+v", points)
		}
		if err := f.stop(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestStoppingSavesTheRunningMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, time.Hour)
		f.send(20, 42, 1)
		if err := f.stop(); err != nil {
			t.Fatal(err)
		}
		stored, _ := f.store.UsageByApp(t.Context(), time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
		if len(stored) != 1 || stored[0].Received != 42 || len(f.store.alerts) != 1 {
			t.Fatalf("stored %+v and %d alerts, want mail's 42 bytes and its alert", stored, len(f.store.alerts))
		}
	})
}

func TestFailedSaveIsReportedAndRetriedWithoutLoss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, time.Hour)
		f.store.setFail(errors.New("disk full"))
		f.send(20, 100, 0)
		time.Sleep(70 * time.Second)
		f.send(20, 10, 0)
		time.Sleep(60 * time.Second)

		if problem := f.Status().Problem; !strings.Contains(problem, "disk full") {
			t.Fatalf("problem = %q, want the store error", problem)
		}
		if f.Status().NotRecording {
			t.Error("a full disk is reported as missing traffic")
		}
		if got := f.usage(mail).Received; got != 110 {
			t.Fatalf("usage while failing = %d, want 110", got)
		}

		f.store.setFail(nil)
		time.Sleep(2 * time.Second)
		if problem := f.Status().Problem; problem != "" {
			t.Fatalf("problem = %q after recovery", problem)
		}
		if len(f.store.minutes) != 2 || len(f.store.alerts) != 1 {
			t.Fatalf("stored %d minutes and %d alerts, want 2 and 1", len(f.store.minutes), len(f.store.alerts))
		}
		if got := f.usage(mail).Received; got != 110 {
			t.Fatalf("usage after recovery = %d, want 110", got)
		}
		f.stop()
	})
}

func TestUnsavedHistoryIsLimited(t *testing.T) {
	r := &Recorder{pending: map[time.Time]usageByApp{}}
	base := time.Unix(0, 0)
	for i := range maxPendingMinutes + 3 {
		r.pending[base.Add(time.Duration(i)*time.Minute)] = usageByApp{}
	}
	r.dropOldestPending()
	if _, kept := r.pending[base.Add(2*time.Minute)]; kept || len(r.pending) != maxPendingMinutes {
		t.Fatalf("kept %d minutes, oldest dropped: %v", len(r.pending), !kept)
	}
}

func TestNewAppRaisesOneAlert(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, time.Hour, browser)
		f.send(10, 1, 1) // known from before
		f.send(20, 1, 1)
		f.send(20, 1, 1)
		f.send(4, 1, 1)  // Windows itself
		f.send(99, 1, 1) // unidentified
		time.Sleep(2 * time.Second)

		if len(f.store.alerts) != 2 || f.store.alerts[1].App.ID != mail.ID || f.store.alerts[1].Silent {
			t.Fatalf("alerts = %+v, want one loud alert for mail after the known browser", f.store.alerts)
		}
		f.stop()
	})
}

func TestAlertsAreSilentOnlyWhileLearning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, 0)
		if f.Status().LearningUntil.IsZero() {
			t.Fatal("status does not mention learning")
		}
		time.Sleep(LearningPeriod - time.Second)
		f.send(10, 1, 1)
		time.Sleep(2 * time.Second)
		f.send(20, 1, 1)
		time.Sleep(2 * time.Second)

		if len(f.store.alerts) != 2 || !f.store.alerts[0].Silent || f.store.alerts[1].Silent {
			t.Fatalf("alerts = %+v, want silent then loud", f.store.alerts)
		}
		if !f.Status().LearningUntil.IsZero() {
			t.Fatal("status still says learning")
		}
		f.stop()
	})
}

func TestTracingRestartsAfterFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, time.Hour)
		synctest.Wait()
		f.source.fail <- errors.New("access denied")
		synctest.Wait()
		if problem := f.Status().Problem; !strings.Contains(problem, "access denied") {
			t.Fatalf("problem = %q, want the tracing error", problem)
		}
		if !f.Status().NotRecording {
			t.Error("missing traffic is not reported as such")
		}
		time.Sleep(firstRetry + time.Second)
		if f.source.runs != 2 {
			t.Fatalf("started %d times, want 2", f.source.runs)
		}
		f.send(10, 1, 1)
		if problem := f.Status().Problem; problem != "" {
			t.Fatalf("problem = %q although traffic arrives", problem)
		}
		f.stop()
	})
}

func TestLiveGraph(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, time.Hour)
		f.send(10, 300, 30)
		f.send(20, 10, 1)
		time.Sleep(1500 * time.Millisecond)

		points, apps := f.Live(time.Time{})
		if len(points) != 1 || points[0].Received != 310 || points[0].Sent != 31 {
			t.Fatalf("points = %+v", points)
		}
		if len(apps) != 2 || apps[0].App.ID != browser.ID {
			t.Fatalf("apps = %+v, want the browser first", apps)
		}

		time.Sleep(time.Second)
		newer, apps := f.Live(points[0].Start)
		if len(newer) != 1 || newer[0].Total() != 0 || len(apps) != 0 {
			t.Fatalf("a quiet second gave points %+v and apps %+v", newer, apps)
		}

		time.Sleep(10 * time.Minute)
		if points, _ := f.Live(time.Time{}); len(points) != livePoints {
			t.Fatalf("%d points kept, want %d", len(points), livePoints)
		}
		if f.store.prunes != 1 {
			t.Fatalf("pruned %d times in ten minutes, want 1", f.store.prunes)
		}
		f.stop()
	})
}

func TestRepeatedFailuresDoNotFloodTheLog(t *testing.T) {
	var logged strings.Builder
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	synctest.Test(t, func(t *testing.T) {
		f := start(t, time.Hour)
		f.store.setFail(errors.New("disk full"))
		f.send(20, 1, 1)
		time.Sleep(3 * time.Minute) // history and alerts both fail every second
		f.store.setFail(nil)
		f.stop()
	})
	if lines := strings.Count(logged.String(), "\n"); lines > 3 {
		t.Fatalf("%d log lines for two lasting problems:\n%.400s", lines, logged.String())
	}
}

func TestStuckTracingDoesNotKeepDataFromBeingSaved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &memoryStore{installed: time.Now(), minutes: map[time.Time]usageByApp{}}
		release := make(chan struct{})
		source := sourceFunc(func(_ context.Context, handle func(traffic.Flow)) error {
			handle(traffic.Flow{ProcessID: 10, Bytes: traffic.Bytes{Received: 5}})
			<-release // ignores ctx
			return nil
		})
		r, err := NewRecorder(t.Context(), source, namesFunc(testNames), store, time.Now)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()
		time.Sleep(1500 * time.Millisecond)
		cancel()
		synctest.Wait()
		if got := store.total(); got != 5 {
			t.Errorf("%d bytes saved right after the stop, want 5: Windows may not wait long", got)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(time.Minute):
			t.Error("Run waits for tracing forever")
		}
		close(release)
		synctest.Wait()
	})
}

func TestStoppingSavesMinutesAheadOfASetBackClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		back := time.Duration(0)
		store := &memoryStore{installed: time.Now(), minutes: map[time.Time]usageByApp{}}
		source := &fakeSource{flows: make(chan traffic.Flow), fail: make(chan error)}
		r, err := NewRecorder(t.Context(), source, namesFunc(testNames), store, func() time.Time { return time.Now().Add(-back) })
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()
		source.flows <- traffic.Flow{ProcessID: 10, Bytes: traffic.Bytes{Received: 5}}
		synctest.Wait()
		back = time.Hour
		cancel()
		if err := <-done; err != nil || store.total() != 5 {
			t.Fatalf("saved %d bytes, %v; want 5", store.total(), err)
		}
	})
}

func TestSlowSavingDoesNotStopTheLiveGraph(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, time.Hour, browser)
		f.store.mu.Lock()
		f.store.delay = 30 * time.Second
		f.store.mu.Unlock()
		f.send(10, 1, 1)
		time.Sleep(80 * time.Second) // the save at 60 s is still running
		if points, _ := f.Live(time.Time{}); len(points) < 79 {
			t.Errorf("%d live points after 80 s", len(points))
		}
		f.store.mu.Lock()
		f.store.delay = 0
		f.store.mu.Unlock()
		f.stop()
	})
}

func TestDamagedHistoryEndsTheRecorder(t *testing.T) {
	damaged := fmt.Errorf("read page 7: %w", ErrDamaged)
	ended := func(t *testing.T, f *fixture) {
		t.Helper()
		time.Sleep(2 * time.Minute)
		if err := f.stop(); !errors.Is(err, ErrDamaged) {
			t.Errorf("Run = %v, want ErrDamaged", err)
		}
	}
	t.Run("while saving", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := start(t, time.Hour, browser)
			f.send(10, 1, 1)
			f.store.setFail(damaged)
			ended(t, f)
		})
	})
	t.Run("while reading", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := start(t, time.Hour)
			f.store.mu.Lock()
			f.store.failRead = damaged
			f.store.mu.Unlock()
			if _, err := f.Series(t.Context(), time.Now(), time.Now().Add(time.Hour), time.Minute, ""); err == nil {
				t.Error("no error")
			}
			ended(t, f)
		})
	})
}

func TestAlertUsesTheNameFoundInTheMeantime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		app := browser
		store := &memoryStore{installed: time.Now().Add(-time.Hour), minutes: map[time.Time]usageByApp{}}
		source := &fakeSource{flows: make(chan traffic.Flow), fail: make(chan error)}
		r, err := NewRecorder(t.Context(), source, namesFunc(func(uint32) traffic.App { return app }), store, time.Now)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()
		source.flows <- traffic.Flow{ProcessID: 10, Bytes: traffic.Bytes{Received: 5}}
		synctest.Wait()
		app.Name = "Browser"
		time.Sleep(1500 * time.Millisecond)
		if alerts, _ := store.Alerts(ctx, 0, 1); len(alerts) != 1 || alerts[0].App.Name != "Browser" {
			t.Errorf("alerts = %+v, want the name Browser", alerts)
		}
		cancel()
		<-done
	})
}

type sourceFunc func(context.Context, func(traffic.Flow)) error

func (f sourceFunc) Run(ctx context.Context, handle func(traffic.Flow)) error { return f(ctx, handle) }
