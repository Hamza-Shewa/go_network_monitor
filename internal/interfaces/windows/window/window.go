// Package window shows the main window: a WebView2 page with the traffic graph,
// usage per app, alerts and system load. The page is part of the program and
// never uses the network.
package window

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"usage_monitor/internal/domain/telemetry"
)

var (
	// ErrRuntimeMissing means Windows has no WebView2 Runtime to show the page.
	ErrRuntimeMissing = errors.New("the Microsoft Edge WebView2 Runtime is not installed; get it from https://developer.microsoft.com/microsoft-edge/webview2/")
	// ErrServiceNotInstalled may be returned (or wrapped) by API.Get. The page
	// then explains how to install the service instead of showing an error.
	ErrServiceNotInstalled = errors.New("the background service is not installed")
)

// API answers the requests described in package protocol.
type API interface {
	// Get returns the JSON body for a path such as "/v1/series?from=1&to=2". It
	// is called from several goroutines. Its error text is shown to the user.
	Get(ctx context.Context, pathAndQuery string) (json.RawMessage, error)
}

// SystemFunc returns the latest reading, and false when there is none yet. It
// is called from several goroutines.
type SystemFunc func() (telemetry.MetricSample, bool)

// DefaultTitle is used when Options has no title.
const DefaultTitle = "Usage Monitor"

type Options struct {
	// Title also tells windows apart for Show.
	Title  string
	API    API
	System SystemFunc
	// SystemInterval is the time between two readings of System.
	SystemInterval time.Duration
	// StartTab is "graph", "apps", "alerts" or "system". Empty means "graph".
	StartTab string
	// DataDir is the folder where WebView2 keeps its own files.
	DataDir string
	// Debug allows the developer tools.
	Debug bool
}
