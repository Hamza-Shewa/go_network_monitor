package etw

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"usage_monitor/internal/domain/traffic"
)

// stopTimeout is how long Run waits for Windows to end a stopped trace.
const stopTimeout = 5 * time.Second

// ProcessObserver is told which programs start and exit.
type ProcessObserver interface {
	// Started reports a new process. imagePath is a kernel path such as
	// \Device\HarddiskVolume3\app.exe, or empty when it is not known. The ID may
	// have belonged to another process before.
	Started(processID uint32, imagePath string)
	// Exited reports the end of a process. Some of its traffic may still follow.
	Exited(processID uint32)
	// Reset is called when a trace starts. Starts and exits may have been missed
	// before it.
	Reset()
}

// event is one trace event. data is only valid during the call that delivers it.
type event struct {
	process bool // from the process provider, otherwise from the network provider
	id      uint16
	version uint8
	data    []byte
}

// session is a trace session that is already collecting events.
type session interface {
	// Process delivers events one at a time until the session ends.
	Process(handle func(event)) error
	// Close ends the session, which makes Process return.
	Close() error
}

// Source implements the traffic FlowSource. It needs administrator rights.
type Source struct {
	processes   ProcessObserver
	open        func() (session, error)
	stopTimeout time.Duration
}

func NewSource(processes ProcessObserver) *Source {
	return &Source{processes: processes, stopTimeout: stopTimeout, open: func() (session, error) {
		return openSession(sessionName)
	}}
}

// Run delivers transfers until ctx is cancelled. The error matches
// windows.ERROR_ACCESS_DENIED when the program lacks the rights to trace.
func (s *Source) Run(ctx context.Context, handle func(traffic.Flow)) error {
	if ctx.Err() != nil {
		return nil
	}
	trace, err := s.open()
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("start network tracing: %w", err)
	}

	s.processes.Reset()
	d := &dispatcher{processes: s.processes, handle: handle}
	ended := make(chan error, 1)
	go func() { ended <- trace.Process(d.dispatch) }()

	select {
	case <-ctx.Done():
		d.stop()
		// Errors are not reported: the caller asked for the end, and a session
		// that stays behind is removed at the next start.
		_ = trace.Close()
		select {
		case <-ended:
		case <-time.After(s.stopTimeout):
		}
		return nil
	case err := <-ended:
		d.stop()
		// Processing can fail while the session itself is still alive.
		_ = trace.Close()
		if ctx.Err() != nil {
			return nil
		}
		if err == nil {
			err = errors.New("the trace session was stopped from outside")
		}
		return fmt.Errorf("network tracing ended: %w", err)
	}
}

// dispatcher hands events to the caller until it is stopped. Windows still
// delivers buffered events after a session was told to end, and the caller does
// not expect any once Run returned.
type dispatcher struct {
	processes ProcessObserver
	handle    func(traffic.Flow)

	mu      sync.Mutex
	stopped bool
}

func (d *dispatcher) stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stopped = true
}

func (d *dispatcher) dispatch(e event) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped {
		return
	}

	if !e.process {
		if flow, ok := parseFlow(e.id, e.data); ok {
			d.handle(flow)
		}
		return
	}
	processID, ok := parseProcessID(e.data)
	if !ok {
		return
	}
	switch e.id {
	case processStarted:
		// Report it even without a name, so that a reused ID does not keep the
		// name of the process before it.
		d.processes.Started(processID, parseImageName(e.version, e.data))
	case processExited:
		d.processes.Exited(processID)
	}
}
