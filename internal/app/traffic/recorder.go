package traffic

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sync"
	"time"

	"usage_monitor/internal/domain/traffic"
)

const (
	// LearningPeriod is how long after installation new apps are noted without a
	// pop-up, so that everything already in use does not raise one.
	LearningPeriod = 10 * time.Minute

	livePoints      = 300 // five minutes, one per second
	pruneInterval   = time.Hour
	shutdownTimeout = 5 * time.Second
	firstRetry      = 5 * time.Second
	longestRetry    = time.Minute
	// maxPendingMinutes limits memory when history cannot be saved for long.
	maxPendingMinutes = 24 * 60
)

// Recorder adds up traffic per app, saves it every minute and notices apps that
// use the network for the first time.
type Recorder struct {
	source FlowSource
	names  ProcessNames
	store  Store
	now    func() time.Time

	startedAt     time.Time
	learningUntil time.Time

	// saving keeps a query from running while traffic is on its way from
	// pending to the store, when it would be counted twice or not at all.
	// It is taken before mu.
	saving sync.RWMutex

	mu            sync.Mutex
	second        usageByApp
	pending       map[time.Time]usageByApp // by minute, not saved yet
	points        []traffic.Point
	lastSecond    []traffic.Usage
	known         map[traffic.AppID]bool
	firstSeen     []traffic.Alert // waiting to be saved
	sourceProblem string
	storeProblem  string
	alertProblem  string
}

type usageByApp map[traffic.AppID]traffic.Usage

func (u usageByApp) add(app traffic.App, bytes traffic.Bytes) {
	// Storing the app each time keeps its newest name.
	u[app.ID] = traffic.Usage{App: app, Bytes: u[app.ID].Bytes.Add(bytes)}
}

func (u usageByApp) sorted() []traffic.Usage {
	list := make([]traffic.Usage, 0, len(u))
	for _, usage := range u {
		list = append(list, usage)
	}
	slices.SortFunc(list, func(a, b traffic.Usage) int {
		return cmp.Or(cmp.Compare(b.Total(), a.Total()), cmp.Compare(a.App.ID, b.App.ID))
	})
	return list
}

// NewRecorder reads what the store already knows.
func NewRecorder(ctx context.Context, source FlowSource, names ProcessNames, store Store, now func() time.Time) (*Recorder, error) {
	installed, err := store.InstalledAt(ctx)
	if err != nil {
		return nil, fmt.Errorf("read install time: %w", err)
	}
	ids, err := store.KnownApps(ctx)
	if err != nil {
		return nil, fmt.Errorf("read known apps: %w", err)
	}

	r := &Recorder{
		source:        source,
		names:         names,
		store:         store,
		now:           now,
		startedAt:     now(),
		learningUntil: installed.Add(LearningPeriod),
		second:        usageByApp{},
		pending:       map[time.Time]usageByApp{},
		// Unidentified traffic is not an app to warn about.
		known: map[traffic.AppID]bool{traffic.SystemApp: true, traffic.UnknownApp: true},
	}
	for _, id := range ids {
		r.known[id] = true
	}
	return r, nil
}

// Run records until ctx is cancelled, then saves what is left.
func (r *Recorder) Run(ctx context.Context) error {
	var reading sync.WaitGroup
	reading.Go(func() { r.readSource(ctx) })

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var lastPrune time.Time
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-ticker.C:
			now := r.now()
			r.closeSecond(now)
			r.saveAlerts(ctx)
			r.save(ctx, now.Truncate(time.Minute))
			if now.Sub(lastPrune) >= pruneInterval {
				lastPrune = now
				if err := r.store.Prune(ctx, now); err != nil && ctx.Err() == nil {
					log.Printf("delete old history: %v", err)
				}
			}
		}
	}

	reading.Wait()
	// ctx is already cancelled, but the last minute still has to be saved.
	final, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	r.saveAlerts(final)
	return r.save(final, r.now().Add(time.Minute))
}

// readSource restarts tracing when it fails, waiting longer each time.
func (r *Recorder) readSource(ctx context.Context) {
	wait := firstRetry
	for {
		started := r.now()
		err := r.source.Run(ctx, r.handle)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			err = errors.New("tracing ended unexpectedly")
		}
		log.Printf("traffic tracing failed: %v", err)
		r.setProblem(&r.sourceProblem, fmt.Sprintf("Traffic is not being recorded: %v", err))

		if r.now().Sub(started) > longestRetry {
			wait = firstRetry // it worked for a while
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, longestRetry)
	}
}

// handle runs for every transfer on the machine, so it only adds numbers.
func (r *Recorder) handle(flow traffic.Flow) {
	app := r.names.App(flow.ProcessID)
	now := r.now()
	minute := now.UTC().Truncate(time.Minute)

	r.mu.Lock()
	defer r.mu.Unlock()

	r.sourceProblem = ""
	r.second.add(app, flow.Bytes)
	usage := r.pending[minute]
	if usage == nil {
		usage = usageByApp{}
		r.pending[minute] = usage
	}
	usage.add(app, flow.Bytes)

	if !r.known[app.ID] {
		r.known[app.ID] = true
		r.firstSeen = append(r.firstSeen, traffic.Alert{App: app, At: now, Silent: now.Before(r.learningUntil)})
	}
}

// closeSecond moves the running second into the live graph.
func (r *Recorder) closeSecond(now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()

	var total traffic.Bytes
	for _, usage := range r.second {
		total = total.Add(usage.Bytes)
	}
	r.points = append(r.points, traffic.Point{Start: now.Add(-time.Second), Bytes: total})
	if extra := len(r.points) - livePoints; extra > 0 {
		r.points = slices.Delete(r.points, 0, extra)
	}
	r.lastSecond = r.second.sorted()
	r.second = usageByApp{}
}

func (r *Recorder) saveAlerts(ctx context.Context) {
	r.mu.Lock()
	waiting := r.firstSeen
	r.firstSeen = nil
	r.mu.Unlock()

	for i, alert := range waiting {
		if _, err := r.store.AddAlert(ctx, alert); err != nil {
			if ctx.Err() == nil {
				r.setProblem(&r.alertProblem, fmt.Sprintf("Alerts are not being saved: %v", err))
			}
			r.mu.Lock()
			r.firstSeen = append(slices.Clone(waiting[i:]), r.firstSeen...)
			r.mu.Unlock()
			return
		}
	}
	if len(waiting) > 0 {
		r.setProblem(&r.alertProblem, "")
	}
}

// save stores every pending minute that started before the given time. What
// cannot be stored stays pending for the next try.
func (r *Recorder) save(ctx context.Context, before time.Time) error {
	r.mu.Lock()
	var minutes []time.Time
	for minute := range r.pending {
		if minute.Before(before) {
			minutes = append(minutes, minute)
		}
	}
	r.mu.Unlock()
	if len(minutes) == 0 {
		return nil
	}
	slices.SortFunc(minutes, time.Time.Compare)

	for _, minute := range minutes {
		if err := r.saveMinute(ctx, minute); err != nil {
			err = fmt.Errorf("save minute %s: %w", minute.Format(time.RFC3339), err)
			if ctx.Err() == nil {
				r.setProblem(&r.storeProblem, fmt.Sprintf("History is not being saved: %v", err))
			}
			r.dropOldestPending()
			return err
		}
	}
	r.setProblem(&r.storeProblem, "")
	return nil
}

func (r *Recorder) saveMinute(ctx context.Context, minute time.Time) error {
	r.saving.Lock()
	defer r.saving.Unlock()

	r.mu.Lock()
	usage := r.pending[minute]
	delete(r.pending, minute)
	r.mu.Unlock()

	err := r.store.Record(ctx, minute, usage.sorted())
	if err != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		// Traffic may have been added again if the clock was set back.
		if added := r.pending[minute]; added != nil {
			for _, u := range added {
				usage.add(u.App, u.Bytes)
			}
		}
		r.pending[minute] = usage
	}
	return err
}

func (r *Recorder) dropOldestPending() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for len(r.pending) > maxPendingMinutes {
		var oldest time.Time
		for minute := range r.pending {
			if oldest.IsZero() || minute.Before(oldest) {
				oldest = minute
			}
		}
		delete(r.pending, oldest)
	}
}

// setProblem logs a problem when it changes, not every time it repeats.
func (r *Recorder) setProblem(field *string, problem string) {
	r.mu.Lock()
	changed := *field != problem
	*field = problem
	r.mu.Unlock()
	if changed && problem != "" {
		log.Print(problem)
	}
}

// Status describes the recorder itself.
type Status struct {
	StartedAt time.Time
	// Problem is empty when traffic is being recorded and saved.
	Problem string
	// LearningUntil is zero once learning is over.
	LearningUntil time.Time
}

func (r *Recorder) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	status := Status{StartedAt: r.startedAt, Problem: cmp.Or(r.sourceProblem, r.storeProblem, r.alertProblem)}
	if r.now().Before(r.learningUntil) {
		status.LearningUntil = r.learningUntil
	}
	return status
}

// Live returns the points that start later than after, and what each app moved
// in the latest finished second.
func (r *Recorder) Live(after time.Time) ([]traffic.Point, []traffic.Usage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var points []traffic.Point
	for _, p := range r.points {
		if p.Start.After(after) {
			points = append(points, p)
		}
	}
	return points, slices.Clone(r.lastSecond)
}

// UsageByApp returns the totals per app in [from, to), largest first. It
// includes traffic that is not saved yet.
func (r *Recorder) UsageByApp(ctx context.Context, from, to time.Time) ([]traffic.Usage, error) {
	r.saving.RLock()
	defer r.saving.RUnlock()

	stored, err := r.store.UsageByApp(ctx, from, to)
	if err != nil {
		return nil, err
	}
	total := usageByApp{}
	for _, usage := range stored {
		total.add(usage.App, usage.Bytes)
	}
	r.eachPending(from, to, func(_ time.Time, usage traffic.Usage) {
		total.add(usage.App, usage.Bytes)
	})
	return total.sorted(), nil
}

// Series returns one point per step in [from, to). It includes traffic that is
// not saved yet. An empty app means all apps together.
func (r *Recorder) Series(ctx context.Context, from, to time.Time, step time.Duration, app traffic.AppID) ([]traffic.Point, error) {
	r.saving.RLock()
	defer r.saving.RUnlock()

	points, err := r.store.Series(ctx, from, to, step, app)
	if err != nil {
		return nil, err
	}
	r.eachPending(from, to, func(minute time.Time, usage traffic.Usage) {
		index := int(minute.Sub(from) / step)
		if (app == "" || app == usage.App.ID) && index < len(points) {
			points[index].Bytes = points[index].Bytes.Add(usage.Bytes)
		}
	})
	return points, nil
}

func (r *Recorder) eachPending(from, to time.Time, visit func(minute time.Time, usage traffic.Usage)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for minute, usage := range r.pending {
		if minute.Before(from) || !minute.Before(to) {
			continue
		}
		for _, u := range usage {
			visit(minute, u)
		}
	}
}

// Alerts returns alerts with an ID above after, newest first.
func (r *Recorder) Alerts(ctx context.Context, after int64, limit int) ([]traffic.Alert, error) {
	return r.store.Alerts(ctx, after, limit)
}
