// Package protocol defines what the service tells the tray and the window. Both
// sides speak HTTP with JSON over a Windows named pipe. Every request is a GET:
// nothing here can change the service or the machine.
package protocol

// PipeName is where the service listens.
const PipeName = `\\.\pipe\usage_monitor`

// Version changes when an older client could misread an answer.
const Version = 1

// Request paths. Times are Unix milliseconds, sizes are bytes.
const (
	PathStatus = "/v1/status" // Status
	PathLive   = "/v1/live"   // Live; after=<ms> leaves out older points
	PathApps   = "/v1/apps"   // []AppUsage; from, to
	PathSeries = "/v1/series" // []Point; from, to, step (seconds), app (optional)
	PathAlerts = "/v1/alerts" // []Alert, newest first; after=<id>, limit
)

type Status struct {
	Version   int   `json:"version"`
	StartedAt int64 `json:"startedAt"`
	// Problem says what goes wrong. Empty when all is well.
	Problem string `json:"problem,omitempty"`
	// NotRecording means that traffic itself is not seen, so that live numbers
	// are wrong too. Otherwise the problem is with saving.
	NotRecording bool `json:"notRecording,omitempty"`
	// LearningUntil is when new apps start to raise pop-ups. 0 once that time
	// has passed.
	LearningUntil int64 `json:"learningUntil,omitempty"`
}

type App struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path,omitempty"`
}

type AppUsage struct {
	App      App    `json:"app"`
	Received uint64 `json:"received"`
	Sent     uint64 `json:"sent"`
}

type Point struct {
	Time     int64  `json:"time"`
	Received uint64 `json:"received"`
	Sent     uint64 `json:"sent"`
}

// Live is the last few minutes, one point per second, and what each app moved
// during the latest second.
type Live struct {
	Points []Point    `json:"points"`
	Apps   []AppUsage `json:"apps"`
}

type Alert struct {
	ID     int64 `json:"id"`
	App    App   `json:"app"`
	Time   int64 `json:"time"`
	Silent bool  `json:"silent,omitempty"`
}

// Error is the body of every answer that is not 200.
type Error struct {
	Error string `json:"error"`
}
