package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"usage_monitor/internal/domain/telemetry"
	"usage_monitor/internal/interfaces/windows/window"
	"usage_monitor/internal/protocol"
)

// The states the page must cope with.
const (
	stateNormal       = "normal"
	stateEmpty        = "empty"
	stateNotInstalled = "notinstalled"
	stateNotRunning   = "notrunning"
	stateProblem      = "problem"
	stateLearning     = "learning"
)

var states = []string{stateNormal, stateEmpty, stateNotInstalled, stateNotRunning, stateProblem, stateLearning}

// maxPoints and minStep are the limits of the real service.
const (
	maxPoints = 5000
	minStep   = time.Minute
)

type fakeApp struct {
	protocol.App
	received, sent float64 // average bytes per second while in use
	phase          float64
}

func newFakeApp(path, name string, received, sent, phase float64) fakeApp {
	return fakeApp{protocol.App{ID: strings.ToLower(path), Name: name, Path: path}, received, sent, phase}
}

var fakeApps = []fakeApp{
	newFakeApp(`C:\Program Files\Google\Chrome\Application\chrome.exe`, "chrome", 420e3, 31e3, 0.3),
	newFakeApp(`C:\Program Files (x86)\Steam\steam.exe`, "steam", 900e3, 9e3, 2.1),
	newFakeApp(`C:\Users\sam\AppData\Local\Microsoft\OneDrive\OneDrive.exe`, "OneDrive", 12e3, 160e3, 4.0),
	newFakeApp(`C:\Windows\System32\svchost.exe`, "svchost", 60e3, 4e3, 1.2),
	newFakeApp(`C:\Users\sam\AppData\Roaming\Spotify\Spotify.exe`, "Spotify", 38e3, 1e3, 5.1),
	newFakeApp(`C:\Program Files\WindowsApps\MSTeams_24004.1307.2669.7070_x64__8wekyb3d8bbwe\ms-teams.exe`, "ms-teams", 55e3, 48e3, 3.3),
	newFakeApp(`C:\Users\sam\AppData\Local\Programs\Microsoft VS Code\Code.exe`, "Code", 7e3, 2e3, 0.9),
	newFakeApp(`C:\Program Files\Mozilla Thunderbird\thunderbird.exe`, "thunderbird", 3e3, 900, 2.8),
	newFakeApp(`C:\Users\sam\Downloads\a-very-long-program-name-that-does-not-fit-anywhere-because-someone-liked-typing\a-very-long-program-name-that-does-not-fit-anywhere.exe`, "a-very-long-program-name-that-does-not-fit-anywhere", 900, 300, 1.9),
	newFakeApp(`C:\Users\sam\Downloads\<img src=x onerror=alert(1)>.exe`, "<img src=x onerror=alert(1)>", 200, 90, 0.1),
	newFakeApp(`D:\أدوات\مزامنة.exe`, "مزامنة", 400, 500, 4.4),
	{protocol.App{ID: "system", Name: "Windows system"}, 2e3, 2e3, 5.5},
	{protocol.App{ID: "unknown", Name: "Unknown"}, 20, 10, 3.0},
}

// fakeService answers like the real one. Its numbers depend only on the time, so
// a graph does not change between two requests.
type fakeService struct {
	state string
	now   func() time.Time
}

func newFakeService(state string, now func() time.Time) (*fakeService, error) {
	if state == "" {
		state = stateNormal
	}
	if !slices.Contains(states, state) {
		return nil, fmt.Errorf("unknown state %q; use one of %s", state, strings.Join(states, ", "))
	}
	return &fakeService{state: state, now: now}, nil
}

func (f *fakeService) Get(_ context.Context, pathAndQuery string) (json.RawMessage, error) {
	switch f.state {
	case stateNotInstalled:
		return nil, window.ErrServiceNotInstalled
	case stateNotRunning:
		return nil, errors.New("open the service pipe: the system cannot find the file specified")
	}
	request, err := url.Parse(pathAndQuery)
	if err != nil {
		return nil, err
	}
	query := numbers{values: request.Query()}
	var answer any
	switch request.Path {
	case protocol.PathStatus:
		answer = f.status()
	case protocol.PathLive:
		answer = f.live(query.optional("after"))
	case protocol.PathApps:
		answer = f.usage(query.required("from"), query.required("to"))
	case protocol.PathSeries:
		answer, err = f.series(query.required("from"), query.required("to"), query.required("step"), query.values.Get("app"))
	case protocol.PathAlerts:
		answer = f.alerts(query.optional("after"), query.optional("limit"))
	default:
		err = fmt.Errorf("unknown path %s", request.Path)
	}
	if err := cmp.Or(query.err, err); err != nil {
		return nil, err
	}
	return json.Marshal(answer)
}

// numbers reads whole numbers from a query and remembers the first failure.
type numbers struct {
	values url.Values
	err    error
}

func (n *numbers) required(name string) int64 {
	number, err := strconv.ParseInt(n.values.Get(name), 10, 64)
	if err != nil && n.err == nil {
		n.err = fmt.Errorf("%s: %w", name, err)
	}
	return number
}

func (n *numbers) optional(name string) int64 {
	if !n.values.Has(name) {
		return 0
	}
	return n.required(name)
}

func (f *fakeService) status() protocol.Status {
	status := protocol.Status{Version: protocol.Version, StartedAt: f.now().Add(-49 * time.Hour).UnixMilli()}
	switch f.state {
	case stateProblem:
		status.Problem = "Another program is using Windows network tracing. Close other network monitors, then restart the service."
		status.NotRecording = true
	case stateLearning, stateEmpty:
		status.LearningUntil = f.now().Add(5*24*time.Hour + 3*time.Hour).UnixMilli()
	}
	return status
}

// rate returns what an app moves per second at some time: busy by day, quiet at
// night, and never quite even.
func (a fakeApp) rate(at time.Time) (received, sent float64) {
	seconds := float64(at.Unix())
	hour := float64(at.Hour()) + float64(at.Minute())/60
	day := max(0.04, math.Sin((hour-6)/18*math.Pi))
	slow := 1 + math.Sin(seconds/2600+a.phase*3)*0.8
	week := 1 + 0.7*math.Sin(seconds/86400*2.4+a.phase*5)
	return a.received * day * slow * week, a.sent * day * slow * max(0.1, 2-week)
}

func (f *fakeService) live(after int64) protocol.Live {
	live := protocol.Live{Points: []protocol.Point{}, Apps: []protocol.AppUsage{}}
	if f.state == stateEmpty {
		return live
	}
	end := f.now().Truncate(time.Second)
	if f.state == stateProblem {
		end = end.Add(-2 * time.Minute) // recording stopped a while ago
	}
	for at := end.Add(-299 * time.Second); !at.After(end); at = at.Add(time.Second) {
		received, sent := 0.0, 0.0
		for _, app := range fakeApps {
			r, s := app.second(at)
			received, sent = received+r, sent+s
		}
		if at.UnixMilli() >= after {
			live.Points = append(live.Points, protocol.Point{Time: at.UnixMilli(), Received: uint64(received), Sent: uint64(sent)})
		}
	}
	if f.state == stateProblem {
		return live
	}
	for _, app := range fakeApps {
		if received, sent := app.second(end); received+sent >= 1 {
			live.Apps = append(live.Apps, protocol.AppUsage{App: app.App, Received: uint64(received), Sent: uint64(sent)})
		}
	}
	return live
}

// second is the traffic of one app in one second, which comes in bursts. It does
// not follow the time of day, so the graph is never empty.
func (a fakeApp) second(at time.Time) (received, sent float64) {
	seconds := float64(at.Unix())
	burst := math.Pow(max(0, math.Sin(seconds/23+a.phase*7)), 3) + 0.5*math.Pow(max(0, math.Sin(seconds/7.3+a.phase*2)), 8)
	jitter := 0.8 + 0.4*math.Abs(math.Sin(seconds*12.9898+a.phase*78.2))
	return a.received * burst * jitter * 3, a.sent * burst * jitter * 3
}

// amount adds up an app's traffic in [from, to) that has already happened.
func (f *fakeService) amount(app fakeApp, from, to time.Time) (received, sent float64) {
	const step = 10 * time.Minute
	to = minTime(to, f.now())
	for at := from; at.Before(to); at = at.Add(step) {
		length := min(step, to.Sub(at)).Seconds()
		r, s := app.rate(at)
		received, sent = received+r*length, sent+s*length
	}
	return received, sent
}

func (f *fakeService) usage(from, to int64) []protocol.AppUsage {
	list := []protocol.AppUsage{}
	if f.state == stateEmpty {
		return list
	}
	for _, app := range fakeApps {
		received, sent := f.amount(app, time.UnixMilli(from), time.UnixMilli(to))
		if received+sent >= 1 {
			list = append(list, protocol.AppUsage{App: app.App, Received: uint64(received), Sent: uint64(sent)})
		}
	}
	slices.SortFunc(list, func(a, b protocol.AppUsage) int {
		return cmp.Compare(b.Received+b.Sent, a.Received+a.Sent)
	})
	return list
}

func (f *fakeService) series(from, to, stepSeconds int64, appID string) ([]protocol.Point, error) {
	step := time.Duration(stepSeconds) * time.Second
	start, end := time.UnixMilli(from), time.UnixMilli(to)
	if step < minStep || !start.Before(end) || end.Sub(start)/step > maxPoints {
		return nil, errors.New("bad period or step")
	}
	points := []protocol.Point{}
	for at := start; at.Before(end); at = at.Add(step) {
		point := protocol.Point{Time: at.UnixMilli()}
		for _, app := range fakeApps {
			if f.state != stateEmpty && (appID == "" || appID == app.ID) {
				received, sent := f.amount(app, at, at.Add(step))
				point.Received += uint64(received)
				point.Sent += uint64(sent)
			}
		}
		points = append(points, point)
	}
	return points, nil
}

func (f *fakeService) alerts(after, limit int64) []protocol.Alert {
	list := []protocol.Alert{}
	if f.state == stateEmpty {
		return list
	}
	for i, app := range fakeApps {
		alert := protocol.Alert{
			ID:     int64(len(fakeApps) - i),
			App:    app.App,
			Time:   f.now().Add(-time.Duration(i*i)*97*time.Minute - 4*time.Minute).UnixMilli(),
			Silent: f.state == stateLearning || i > 5,
		}
		if alert.ID > after && (limit == 0 || int64(len(list)) < limit) {
			list = append(list, alert)
		}
	}
	return list
}

// System is the latest reading of the tray. It does not need the service.
func (f *fakeService) System() (telemetry.MetricSample, bool) {
	if f.state == stateEmpty {
		return telemetry.MetricSample{}, false
	}
	now := f.now()
	wave := math.Sin(float64(now.UnixMilli()) / 9000)
	return telemetry.MetricSample{
		Timestamp: now,
		System: telemetry.SystemUsage{
			CPUPercent:          24 + 11*wave,
			MemoryUsedBytes:     uint64((11.2 + 0.3*wave) * (1 << 30)),
			MemoryTotalBytes:    32 << 30,
			GPUAvailable:        f.state != stateProblem,
			GPUName:             "NVIDIA GeForce RTX 4070",
			GPUPercent:          41 - 20*wave,
			GPUMemoryUsedBytes:  3 << 30,
			GPUMemoryTotalBytes: 12 << 30,
		},
		Probe: telemetry.ProbeMetrics{
			Target:            "1.1.1.1:443",
			Available:         true,
			Latency:           time.Duration((17 + 3*wave) * float64(time.Millisecond)),
			PacketLossPercent: 2,
			SampledAt:         now,
		},
	}, true
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
