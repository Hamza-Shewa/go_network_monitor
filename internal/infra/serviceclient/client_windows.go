// Package serviceclient asks the background service about recorded traffic.
package serviceclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"usage_monitor/internal/protocol"
)

// ErrNotRunning means nothing listens on the pipe: the service is stopped or
// not installed.
var ErrNotRunning = errors.New("the background service is not running")

const (
	// pipeRights is exactly what the pipe grants to normal users. Asking for the
	// usual GENERIC_WRITE would include creating pipe instances and be refused.
	pipeRights     = 0x12019b
	requestTimeout = 15 * time.Second
	maxAnswer      = 32 << 20
)

// Client is safe for concurrent use.
type Client struct {
	http *http.Client
}

// New returns a client for the named pipe. It connects when first used.
func New(pipe string) *Client {
	return &Client{http: &http.Client{
		Timeout: requestTimeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				conn, err := winio.DialPipeAccess(ctx, pipe, pipeRights)
				if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
					return nil, ErrNotRunning
				}
				return conn, err
			},
			MaxIdleConns:    2,
			IdleConnTimeout: 30 * time.Second,
		},
	}}
}

// Get returns the service's answer to a path from package protocol.
func (c *Client) Get(ctx context.Context, pathAndQuery string) (json.RawMessage, error) {
	if !strings.HasPrefix(pathAndQuery, "/v1/") {
		return nil, fmt.Errorf("unknown request %q", pathAndQuery)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://service"+pathAndQuery, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	response, err := c.http.Do(request)
	if err != nil {
		if errors.Is(err, ErrNotRunning) {
			return nil, ErrNotRunning
		}
		return nil, fmt.Errorf("ask the background service: %w", err)
	}
	defer response.Body.Close()

	body, err := io.ReadAll(io.LimitReader(response.Body, maxAnswer+1))
	if err != nil {
		return nil, fmt.Errorf("read the service's answer: %w", err)
	}
	if len(body) > maxAnswer {
		return nil, errors.New("the service's answer is too large")
	}
	if response.StatusCode != http.StatusOK {
		var failure protocol.Error
		if json.Unmarshal(body, &failure) == nil && failure.Error != "" {
			return nil, errors.New(failure.Error)
		}
		return nil, fmt.Errorf("the service answered %s", response.Status)
	}
	if !json.Valid(body) {
		return nil, errors.New("the service's answer is not valid JSON")
	}
	return body, nil
}

// Status asks how the service is doing.
func (c *Client) Status(ctx context.Context) (protocol.Status, error) {
	return get[protocol.Status](ctx, c, protocol.PathStatus)
}

// Alerts returns alerts with an ID above after, newest first.
func (c *Client) Alerts(ctx context.Context, after int64, limit int) ([]protocol.Alert, error) {
	return get[[]protocol.Alert](ctx, c, fmt.Sprintf("%s?after=%d&limit=%d", protocol.PathAlerts, after, limit))
}

func get[T any](ctx context.Context, c *Client, path string) (T, error) {
	var answer T
	body, err := c.Get(ctx, path)
	if err != nil {
		return answer, err
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return answer, fmt.Errorf("read the service's answer: %w", err)
	}
	return answer, nil
}
