// Package winsvc runs, installs and removes the background service.
package winsvc

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

const (
	// Name is how Windows knows the service.
	Name        = "UsageMonitor"
	displayName = "Usage Monitor"
	description = "Records how much network traffic each app uses, for the Usage Monitor tray app."

	stopWaitHint = 15 * time.Second
)

// Work does the service's job. It calls ready when it can answer, which
// may happen again after it recovered, and returns soon after ctx is cancelled.
type Work func(ctx context.Context, ready func()) error

// Run hosts work as a Windows service. It only works when Windows started this
// process as a service.
func Run(work Work) error {
	isService, err := svc.IsWindowsService()
	if err != nil {
		return fmt.Errorf("check how this was started: %w", err)
	}
	if !isService {
		return errors.New("this mode is started by Windows; use \"install\" to add the service")
	}
	h := &host{work: work}
	if err := svc.Run(Name, h); err != nil {
		return fmt.Errorf("run service: %w", err)
	}
	return h.err
}

type host struct {
	work Work
	err  error
}

// Execute reports the state of work to Windows until it ends.
func (h *host) Execute(_ []string, requests <-chan svc.ChangeRequest, changes chan<- svc.Status) (specific bool, exitCode uint32) {
	const accepts = svc.AcceptStop | svc.AcceptShutdown

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- h.work(ctx, sync.OnceFunc(func() { close(ready) })) }()

	status := svc.Status{State: svc.StartPending, WaitHint: milliseconds(stopWaitHint)}
	changes <- status
	for {
		select {
		case <-ready:
			ready = nil // a nil channel is never ready again
			if status.State == svc.StartPending {
				status = svc.Status{State: svc.Running, Accepts: accepts}
				changes <- status
			}
		case h.err = <-done:
			if h.err != nil {
				// An exit code makes Windows restart the service.
				log.Printf("service failed: %v", h.err)
				return false, uint32(windows.ERROR_EXCEPTION_IN_SERVICE)
			}
			return false, 0
		case request := <-requests:
			switch request.Cmd {
			case svc.Interrogate:
				changes <- status
			case svc.Stop, svc.Shutdown:
				status = svc.Status{State: svc.StopPending, WaitHint: milliseconds(stopWaitHint)}
				changes <- status
				cancel()
			}
		}
	}
}

func milliseconds(d time.Duration) uint32 { return uint32(d / time.Millisecond) }
