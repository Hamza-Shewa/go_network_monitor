// Package pipeapi answers questions about recorded traffic over a named pipe.
package pipeapi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	apptraffic "usage_monitor/internal/app/traffic"
	"usage_monitor/internal/domain/traffic"
	"usage_monitor/internal/protocol"
)

const (
	minStep       = time.Minute
	maxPoints     = 5000
	defaultAlerts = 100
	maxAlerts     = 1000
	maxAppID      = 32 << 10 // the longest path Windows allows
	// maxQueries is how many questions about history run at once. More wait, so
	// that a program that asks without end cannot hold up the recording.
	maxQueries = 4
)

// Queries is what the service can answer.
type Queries interface {
	Status() apptraffic.Status
	Live(after time.Time) ([]traffic.Point, []traffic.Usage)
	UsageByApp(ctx context.Context, from, to time.Time) ([]traffic.Usage, error)
	Series(ctx context.Context, from, to time.Time, step time.Duration, app traffic.AppID) ([]traffic.Point, error)
	Alerts(ctx context.Context, after int64, limit int) ([]traffic.Alert, error)
}

// NewHandler serves queries. It only accepts GET.
func NewHandler(queries Queries) http.Handler {
	h := handler{queries, make(chan struct{}, maxQueries)}
	mux := http.NewServeMux()
	for path, answer := range map[string]answerFunc{
		protocol.PathStatus: h.status,
		protocol.PathLive:   h.live,
		protocol.PathApps:   h.limited(h.apps),
		protocol.PathSeries: h.limited(h.series),
		protocol.PathAlerts: h.limited(h.alerts),
	} {
		mux.Handle("GET "+path, answer)
	}
	return mux
}

type handler struct {
	queries Queries
	running chan struct{} // one element per running query
}

func (h handler) limited(answer answerFunc) answerFunc {
	return func(ctx context.Context, query url.Values) (any, error) {
		select {
		case h.running <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		defer func() { <-h.running }()
		return answer(ctx, query)
	}
}

// badRequest is a mistake by the caller, described for the caller.
type badRequest string

func (e badRequest) Error() string { return string(e) }

type answerFunc func(ctx context.Context, query url.Values) (any, error)

func (f answerFunc) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	status := http.StatusOK
	body, err := f(r.Context(), r.URL.Query())
	if err != nil {
		var bad badRequest
		if errors.As(err, &bad) {
			status, body = http.StatusBadRequest, protocol.Error{Error: bad.Error()}
		} else {
			// Details such as file paths stay in the service log.
			if r.Context().Err() == nil {
				log.Printf("answer %s: %v", r.URL.Path, err)
			}
			status, body = http.StatusInternalServerError, protocol.Error{Error: "the service could not read its history"}
		}
	}
	data, err := json.Marshal(body)
	if err != nil {
		log.Printf("encode answer to %s: %v", r.URL.Path, err)
		http.Error(w, `{"error":"internal error"}`, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data) // the caller has gone away if this fails
}

func (h handler) status(context.Context, url.Values) (any, error) {
	s := h.queries.Status()
	answer := protocol.Status{Version: protocol.Version, StartedAt: s.StartedAt.UnixMilli(), Problem: s.Problem, NotRecording: s.NotRecording}
	if !s.LearningUntil.IsZero() {
		answer.LearningUntil = s.LearningUntil.UnixMilli()
	}
	return answer, nil
}

func (h handler) live(_ context.Context, query url.Values) (any, error) {
	after, err := intParam(query, "after", 0)
	if err != nil {
		return nil, err
	}
	points, apps := h.queries.Live(time.UnixMilli(after))
	return protocol.Live{Points: toPoints(points), Apps: toUsage(apps)}, nil
}

func (h handler) apps(ctx context.Context, query url.Values) (any, error) {
	from, to, err := period(query)
	if err != nil {
		return nil, err
	}
	usage, err := h.queries.UsageByApp(ctx, from, to)
	if err != nil {
		return nil, err
	}
	return toUsage(usage), nil
}

func (h handler) series(ctx context.Context, query url.Values) (any, error) {
	from, to, err := period(query)
	if err != nil {
		return nil, err
	}
	seconds, err := intParam(query, "step", 0)
	if err != nil {
		return nil, err
	}
	if seconds < int64(minStep/time.Second) || seconds > math.MaxInt32 {
		return nil, badRequest(fmt.Sprintf("step must be at least %d seconds", int64(minStep/time.Second)))
	}
	step := time.Duration(seconds) * time.Second
	if to.Sub(from)/step >= maxPoints {
		return nil, badRequest(fmt.Sprintf("period has more than %d steps", maxPoints))
	}
	app := query.Get("app")
	if len(app) > maxAppID {
		return nil, badRequest("app is too long")
	}
	points, err := h.queries.Series(ctx, from, to, step, traffic.AppID(app))
	if err != nil {
		return nil, err
	}
	return toPoints(points), nil
}

func (h handler) alerts(ctx context.Context, query url.Values) (any, error) {
	after, err := intParam(query, "after", 0)
	if err != nil {
		return nil, err
	}
	limit, err := intParam(query, "limit", defaultAlerts)
	if err != nil {
		return nil, err
	}
	if limit < 1 || limit > maxAlerts {
		return nil, badRequest(fmt.Sprintf("limit must be from 1 to %d", maxAlerts))
	}
	alerts, err := h.queries.Alerts(ctx, after, int(limit))
	if err != nil {
		return nil, err
	}
	answer := make([]protocol.Alert, len(alerts))
	for i, a := range alerts {
		answer[i] = protocol.Alert{ID: a.ID, App: toApp(a.App), Time: a.At.UnixMilli(), Silent: a.Silent}
	}
	return answer, nil
}

// period reads from and to. The limits keep later time arithmetic from
// overflowing.
func period(query url.Values) (from, to time.Time, err error) {
	const earliest, latest = 0, 4102444800000 // 1970 to 2100
	var ms [2]int64
	for i, name := range []string{"from", "to"} {
		if ms[i], err = intParam(query, name, -1); err != nil {
			return
		}
		if ms[i] < earliest || ms[i] > latest {
			return from, to, badRequest(name + " must be a time in Unix milliseconds")
		}
	}
	if ms[0] >= ms[1] {
		return from, to, badRequest("from must be before to")
	}
	return time.UnixMilli(ms[0]), time.UnixMilli(ms[1]), nil
}

func intParam(query url.Values, name string, missing int64) (int64, error) {
	text := query.Get(name)
	if text == "" {
		return missing, nil
	}
	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0, badRequest(name + " must be a whole number")
	}
	return value, nil
}

func toApp(a traffic.App) protocol.App {
	path := printable(a.Path)
	return protocol.App{ID: string(a.ID), Name: cmp.Or(printable(a.Name), path, "Unnamed program"), Path: path}
}

// printable drops characters that cannot be seen, because they could disguise a
// name. A program chooses its own name, and for example a right-to-left mark can
// make "exe.txt" out of "txt.exe".
func printable(text string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			return -1
		}
		return r
	}, text))
}

func toUsage(usage []traffic.Usage) []protocol.AppUsage {
	list := make([]protocol.AppUsage, len(usage))
	for i, u := range usage {
		list[i] = protocol.AppUsage{App: toApp(u.App), Received: u.Received, Sent: u.Sent}
	}
	return list
}

func toPoints(points []traffic.Point) []protocol.Point {
	list := make([]protocol.Point, len(points))
	for i, p := range points {
		list[i] = protocol.Point{Time: p.Start.UnixMilli(), Received: p.Received, Sent: p.Sent}
	}
	return list
}
