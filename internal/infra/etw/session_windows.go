package etw

import (
	"errors"
	"fmt"

	"github.com/NextronSystems/etw"
	"golang.org/x/sys/windows"
)

// sessionName is fixed so that a session left behind by a crash can be found.
// Windows keeps sessions after the process that started them is gone.
const sessionName = "usage_monitor_traffic"

var (
	// Microsoft-Windows-Kernel-Network
	networkProvider = windows.GUID{Data1: 0x7dd42a49, Data2: 0x5329, Data3: 0x4832, Data4: [8]byte{0x8d, 0xfd, 0x43, 0xd9, 0x79, 0x15, 0x3a, 0x88}}
	// Microsoft-Windows-Kernel-Process
	processProvider = windows.GUID{Data1: 0x22fb2cd6, Data2: 0x0e7b, Data3: 0x422b, Data4: [8]byte{0xa0, 0xc7, 0x2f, 0xad, 0x1f, 0xd0, 0xe7, 0x16}}
)

const (
	networkIPv4      = 0x10
	networkIPv6      = 0x20
	processLifecycle = 0x10
)

type windowsSession struct {
	session *etw.Session
}

func openSession(name string) (session, error) {
	s, err := startSession(name)
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return nil, fmt.Errorf("administrator rights are needed: %w", err)
		}
		return nil, err
	}
	return windowsSession{s}, nil
}

func startSession(name string) (*etw.Session, error) {
	s, err := etw.NewSession(etw.WithName(name))
	if exists := (etw.ExistsError{}); errors.As(err, &exists) {
		if err := etw.KillSession(name); err != nil && !errors.Is(err, windows.ERROR_WMI_INSTANCE_NOT_FOUND) {
			return nil, fmt.Errorf("stop leftover trace session: %w", err)
		}
		s, err = etw.NewSession(etw.WithName(name))
	}
	if err != nil {
		return nil, err
	}

	// An event carries one of these keywords, never both, so it has to match any
	// of them. Processes come first, to know a program before its traffic.
	err = s.AddProvider(processProvider, etw.WithLevel(etw.TRACE_LEVEL_INFORMATION), etw.WithMatchKeywords(processLifecycle, 0))
	if err == nil {
		err = s.AddProvider(networkProvider, etw.WithLevel(etw.TRACE_LEVEL_INFORMATION), etw.WithMatchKeywords(networkIPv4|networkIPv6, 0))
	}
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func (w windowsSession) Process(handle func(event)) error {
	return w.session.Process(func(e *etw.Event) {
		handle(event{
			process: e.Header.ProviderID == processProvider,
			id:      e.Header.ID,
			version: e.Header.Version,
			data:    e.UserData(),
		})
	})
}

func (w windowsSession) Close() error { return w.session.Close() }
