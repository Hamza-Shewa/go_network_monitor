package window

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
	"time"

	"usage_monitor/internal/domain/telemetry"
)

// callTimeout keeps a silent service from holding a request forever.
const callTimeout = 15 * time.Second

// Bridge answers the page. It is the only way from the page into the program.
type Bridge struct {
	api      API
	system   SystemFunc
	interval time.Duration // between two readings of system
}

func NewBridge(api API, system SystemFunc, interval time.Duration) *Bridge {
	return &Bridge{api: api, system: system, interval: interval}
}

type request struct {
	ID     int64  `json:"id"`
	Method string `json:"method"`
	Path   string `json:"path"`
}

type reply struct {
	ID     int64           `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
	// Code lets the page recognise an error without reading its text.
	Code string `json:"code,omitempty"`
}

const codeNotInstalled = "not-installed"

// Handle answers one request and may take as long as the service does. Anything
// that is not a request gets no answer.
func (b *Bridge) Handle(ctx context.Context, message string) (answer string, ok bool) {
	var req request
	if err := json.Unmarshal([]byte(message), &req); err != nil || req.ID == 0 {
		return "", false
	}
	res := reply{ID: req.ID}
	result, err := b.call(ctx, req)
	if err == nil && !json.Valid(result) {
		err = errors.New("the answer was not valid JSON")
	}
	if err != nil {
		res.Error = err.Error()
		if errors.Is(err, ErrServiceNotInstalled) {
			res.Code = codeNotInstalled
		}
	} else {
		res.Result = result
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return "", false // cannot happen: every field was checked above
	}
	return string(encoded), true
}

func (b *Bridge) call(ctx context.Context, req request) (json.RawMessage, error) {
	switch req.Method {
	case "api":
		if err := checkPath(req.Path); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(ctx, callTimeout)
		defer cancel()
		return b.api.Get(ctx, req.Path)
	case "system":
		return json.Marshal(b.systemView())
	}
	return nil, fmt.Errorf("unknown request %q", req.Method)
}

// checkPath only lets the page read the service's own data.
func checkPath(pathAndQuery string) error {
	parsed, err := url.ParseRequestURI(pathAndQuery)
	if err != nil || parsed.Host != "" || !strings.HasPrefix(pathAndQuery, "/v1/") ||
		path.Clean(parsed.Path) != parsed.Path || strings.ContainsAny(parsed.Path, `\`+"\r\n") {
		return fmt.Errorf("path %q is not allowed", pathAndQuery)
	}
	return nil
}

// systemView is telemetry.MetricSample as the page reads it.
type systemView struct {
	Time           int64     `json:"time"`
	IntervalMs     int64     `json:"intervalMs"` // until the next reading
	CPUPercent     float64   `json:"cpuPercent"`
	MemoryUsed     uint64    `json:"memoryUsed"`
	MemoryTotal    uint64    `json:"memoryTotal"`
	GPUAvailable   bool      `json:"gpuAvailable"`
	GPUName        string    `json:"gpuName"`
	GPUPercent     float64   `json:"gpuPercent"`
	GPUMemoryUsed  uint64    `json:"gpuMemoryUsed"`
	GPUMemoryTotal uint64    `json:"gpuMemoryTotal"`
	Probe          probeView `json:"probe"`
}

type probeView struct {
	Target    string `json:"target"`
	Available bool   `json:"available"`
	// LatencyMs is 0 when the latest check got no answer.
	LatencyMs     float64 `json:"latencyMs"`
	FailedPercent float64 `json:"failedPercent"`
}

// systemView returns nil while there is no reading.
func (b *Bridge) systemView() *systemView {
	if b.system == nil {
		return nil
	}
	sample, ok := b.system()
	if !ok {
		return nil
	}
	view := newSystemView(sample)
	view.IntervalMs = b.interval.Milliseconds()
	return view
}

func newSystemView(sample telemetry.MetricSample) *systemView {
	return &systemView{
		Time:           sample.Timestamp.UnixMilli(),
		CPUPercent:     sample.System.CPUPercent,
		MemoryUsed:     sample.System.MemoryUsedBytes,
		MemoryTotal:    sample.System.MemoryTotalBytes,
		GPUAvailable:   sample.System.GPUAvailable,
		GPUName:        sample.System.GPUName,
		GPUPercent:     sample.System.GPUPercent,
		GPUMemoryUsed:  sample.System.GPUMemoryUsedBytes,
		GPUMemoryTotal: sample.System.GPUMemoryTotalBytes,
		Probe: probeView{
			Target:        sample.Probe.Target,
			Available:     sample.Probe.Available,
			LatencyMs:     float64(sample.Probe.Latency) / float64(time.Millisecond),
			FailedPercent: sample.Probe.PacketLossPercent,
		},
	}
}
