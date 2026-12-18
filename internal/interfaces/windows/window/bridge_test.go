package window

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"usage_monitor/internal/domain/telemetry"
)

func readSource(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

type apiFunc func(ctx context.Context, pathAndQuery string) (json.RawMessage, error)

func (f apiFunc) Get(ctx context.Context, pathAndQuery string) (json.RawMessage, error) {
	return f(ctx, pathAndQuery)
}

func TestCheckPath(t *testing.T) {
	for _, path := range []string{
		"/v1/status",
		"/v1/series?from=1&to=2&step=60&app=c%3A%5Cprogram%20files%5Ca%26b.exe",
		"/v1/alerts?limit=200",
	} {
		if err := checkPath(path); err != nil {
			t.Errorf("%q was refused: %v", path, err)
		}
	}
	for _, path := range []string{
		"", "/", "/v1", "/v2/status", "v1/status", "status",
		"http://example.com/v1/status", "//example.com/v1/status",
		"/v1/../admin", "/v1/%2e%2e/admin", "/v1//status", "/v1/./status", `/v1/..\admin`,
		"/v1/status\r\nHost: x", "/v1/a%0d%0ab", " /v1/status",
	} {
		if err := checkPath(path); err == nil {
			t.Errorf("%q was allowed", path)
		}
	}
}

func handle(t *testing.T, bridge *Bridge, message string) reply {
	t.Helper()
	answer, ok := bridge.Handle(t.Context(), message)
	if !ok {
		t.Fatalf("no answer to %s", message)
	}
	var got reply
	if err := json.Unmarshal([]byte(answer), &got); err != nil {
		t.Fatalf("answer %q: %v", answer, err)
	}
	return got
}

func TestHandlePassesAnswersOn(t *testing.T) {
	var asked string
	bridge := NewBridge(apiFunc(func(ctx context.Context, path string) (json.RawMessage, error) {
		asked = path
		if _, ok := ctx.Deadline(); !ok {
			t.Error("the call has no time limit")
		}
		return json.RawMessage(`{"version":1}`), nil
	}), nil, 0)
	got := handle(t, bridge, `{"id":7,"method":"api","path":"/v1/status"}`)
	if asked != "/v1/status" || got.ID != 7 || string(got.Result) != `{"version":1}` || got.Error != "" {
		t.Errorf("asked %q, got %+v", asked, got)
	}
}

func TestHandleReportsErrors(t *testing.T) {
	tests := []struct {
		name, message, want, code string
		body                      json.RawMessage
		err                       error
	}{
		{name: "service error", message: `{"id":1,"method":"api","path":"/v1/status"}`, err: errors.New("pipe is gone"), want: "pipe is gone"},
		{name: "not installed", message: `{"id":1,"method":"api","path":"/v1/status"}`, err: fmt.Errorf("ask: %w", ErrServiceNotInstalled), want: "not installed", code: "not-installed"},
		{name: "broken answer", message: `{"id":1,"method":"api","path":"/v1/status"}`, body: json.RawMessage(`{"a":`), want: "not valid JSON"},
		{name: "empty answer", message: `{"id":1,"method":"api","path":"/v1/status"}`, want: "not valid JSON"},
		{name: "unknown method", message: `{"id":1,"method":"exec","path":"/v1/status"}`, want: "unknown request"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bridge := NewBridge(apiFunc(func(context.Context, string) (json.RawMessage, error) { return tt.body, tt.err }), nil, 0)
			got := handle(t, bridge, tt.message)
			if !strings.Contains(got.Error, tt.want) || got.Code != tt.code || got.Result != nil {
				t.Errorf("got %+v, want error %q with code %q", got, tt.want, tt.code)
			}
		})
	}
}

func TestHandleKeepsBadPathsFromTheService(t *testing.T) {
	bridge := NewBridge(apiFunc(func(context.Context, string) (json.RawMessage, error) {
		t.Error("the service was asked")
		return nil, nil
	}), nil, 0)
	if got := handle(t, bridge, `{"id":1,"method":"api","path":"/v2/secrets"}`); !strings.Contains(got.Error, "not allowed") {
		t.Errorf("got %+v", got)
	}
}

func TestHandleIgnoresWhatIsNotARequest(t *testing.T) {
	bridge := NewBridge(apiFunc(func(context.Context, string) (json.RawMessage, error) { return nil, nil }), nil, 0)
	for _, message := range []string{"", "hello", "[]", `{"method":"system"}`} {
		if answer, ok := bridge.Handle(t.Context(), message); ok {
			t.Errorf("%q was answered with %q", message, answer)
		}
	}
}

func TestSystemReading(t *testing.T) {
	sample := telemetry.MetricSample{
		Timestamp: time.UnixMilli(1234),
		System: telemetry.SystemUsage{
			CPUPercent: 12.5, MemoryUsedBytes: 1, MemoryTotalBytes: 2,
			GPUAvailable: true, GPUName: "Card", GPUPercent: 3, GPUMemoryUsedBytes: 4, GPUMemoryTotalBytes: 5,
		},
		Probe: telemetry.ProbeMetrics{Target: "1.1.1.1:443", Available: true, Latency: 1500 * time.Microsecond, PacketLossPercent: 6},
	}
	ready := false
	bridge := NewBridge(nil, func() (telemetry.MetricSample, bool) { return sample, ready }, 2*time.Second)
	if got := handle(t, bridge, `{"id":1,"method":"system"}`); got.Error != "" || string(got.Result) != "null" && got.Result != nil {
		t.Errorf("without a reading got %+v, want null", got)
	}
	ready = true
	want := `{"time":1234,"intervalMs":2000,"cpuPercent":12.5,"memoryUsed":1,"memoryTotal":2,"gpuAvailable":true,"gpuName":"Card","gpuPercent":3,"gpuMemoryUsed":4,"gpuMemoryTotal":5,"probe":{"target":"1.1.1.1:443","available":true,"latencyMs":1.5,"failedPercent":6}}`
	if got := handle(t, bridge, `{"id":1,"method":"system"}`); string(got.Result) != want {
		t.Errorf("got  %s\nwant %s", got.Result, want)
	}
	// The page reads these names, so every one of them must occur in it.
	var names map[string]any
	if err := json.Unmarshal([]byte(want), &names); err != nil {
		t.Fatal(err)
	}
	script := readSource(t, "page/app.js")
	for name := range names {
		if !strings.Contains(script, "."+name) && name != "probe" {
			t.Errorf("app.js does not read %q", name)
		}
	}
}
