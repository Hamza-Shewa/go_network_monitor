package winsvc

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	programFolder = "UsageMonitor"
	programFile   = "usage_monitor.exe"
	// ServiceCommand is the argument Windows starts the service with.
	ServiceCommand = "service"

	stopTimeout = 30 * time.Second
)

// DataFolder is where the service keeps history and its log.
func DataFolder() (string, error) {
	base, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return "", fmt.Errorf("find ProgramData: %w", err)
	}
	return filepath.Join(base, programFolder), nil
}

func installFolder() (string, error) {
	base, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", fmt.Errorf("find Program Files: %w", err)
	}
	return filepath.Join(base, programFolder), nil
}

// Install copies this program to Program Files and runs it from there as a
// service. Installing again updates it. It needs admin rights.
//
// The copy matters: a service with system rights that runs from a folder users
// can write to would hand those rights to any program that replaces the file.
func Install() error {
	source, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find this program: %w", err)
	}
	folder, err := installFolder()
	if err != nil {
		return err
	}
	data, err := DataFolder()
	if err != nil {
		return err
	}
	if err := SecureFolder(data); err != nil {
		return err
	}

	manager, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("open service manager: %w", err)
	}
	defer manager.Disconnect()

	service, err := manager.OpenService(Name)
	switch {
	case err == nil:
		defer service.Close()
		if err := stop(service); err != nil {
			return err
		}
	case !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST):
		return fmt.Errorf("open service: %w", err)
	}

	if err := os.MkdirAll(folder, 0o755); err != nil { // inherits the rules of Program Files
		return fmt.Errorf("create %s: %w", folder, err)
	}
	target := filepath.Join(folder, programFile)
	if !strings.EqualFold(source, target) {
		if err := copyFile(source, target); err != nil {
			return err
		}
	}

	config := mgr.Config{
		DisplayName:  displayName,
		Description:  description,
		StartType:    mgr.StartAutomatic,
		ErrorControl: mgr.ErrorNormal,
	}
	if service == nil {
		if service, err = manager.CreateService(Name, target, config, ServiceCommand); err != nil {
			return fmt.Errorf("create service: %w", err)
		}
		defer service.Close()
	} else {
		current, err := service.Config()
		if err != nil {
			return fmt.Errorf("read service settings: %w", err)
		}
		current.DisplayName, current.Description, current.StartType = config.DisplayName, config.Description, config.StartType
		current.BinaryPathName = commandLine(target)
		if err := service.UpdateConfig(current); err != nil {
			return fmt.Errorf("update service: %w", err)
		}
	}
	// Restart after a crash, waiting longer each time; forget failures after a
	// day. Also applies when the service ends itself with an error.
	if err := service.SetRecoveryActions([]mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 5 * time.Minute},
	}, uint32((24 * time.Hour).Seconds())); err != nil {
		return fmt.Errorf("set restart rules: %w", err)
	}
	if err := service.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return fmt.Errorf("set restart rules: %w", err)
	}

	if err := service.Start(); err != nil {
		return fmt.Errorf("start service: %w", err)
	}
	return waitFor(service, svc.Running)
}

// commandLine quotes the path: Windows would otherwise try "C:\Program.exe".
func commandLine(program string) string {
	return `"` + program + `" ` + ServiceCommand
}

// Uninstall stops and removes the service and its program folder. History stays
// unless deleteHistory is set. It needs admin rights.
func Uninstall(deleteHistory bool) error {
	manager, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("open service manager: %w", err)
	}
	defer manager.Disconnect()

	service, err := manager.OpenService(Name)
	switch {
	case err == nil:
		defer service.Close()
		if err := stop(service); err != nil {
			return err
		}
		if err := service.Delete(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
			return fmt.Errorf("remove service: %w", err)
		}
	case !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST):
		return fmt.Errorf("open service: %w", err)
	}

	folder, err := installFolder()
	if err != nil {
		return err
	}
	if err := removeProgram(folder); err != nil {
		return err
	}
	if deleteHistory {
		data, err := DataFolder()
		if err != nil {
			return err
		}
		if err := os.RemoveAll(data); err != nil {
			return fmt.Errorf("delete history: %w", err)
		}
	}
	return nil
}

// removeProgram deletes the program folder. Files in use, such as this program
// when it runs from there, are deleted at the next restart of Windows.
func removeProgram(folder string) error {
	for _, path := range []string{filepath.Join(folder, programFile), folder} {
		err := os.Remove(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			continue
		}
		name, convertErr := windows.UTF16PtrFromString(path)
		if convertErr != nil {
			return convertErr
		}
		if delayErr := windows.MoveFileEx(name, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT); delayErr != nil {
			return fmt.Errorf("delete %s: %w", path, errors.Join(err, delayErr))
		}
	}
	return nil
}

func stop(service *mgr.Service) error {
	status, err := service.Query()
	if err != nil {
		return fmt.Errorf("read service state: %w", err)
	}
	if status.State == svc.Stopped {
		return nil
	}
	if status.State != svc.StopPending {
		if _, err := service.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
			return fmt.Errorf("stop service: %w", err)
		}
	}
	return waitFor(service, svc.Stopped)
}

func waitFor(service *mgr.Service, want svc.State) error {
	for deadline := time.Now().Add(stopTimeout); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		status, err := service.Query()
		if err != nil {
			return fmt.Errorf("read service state: %w", err)
		}
		if status.State == want {
			return nil
		}
		if want == svc.Running && status.State == svc.Stopped {
			return errors.New("the service stopped right after starting; see service.log in its data folder")
		}
	}
	return fmt.Errorf("the service did not react within %s", stopTimeout)
}

// copyFile replaces target in one step, so that a failed copy leaves the old
// program in place.
func copyFile(source, target string) error {
	in, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("read program: %w", err)
	}
	defer in.Close()
	temporary := target + ".new"
	out, err := os.Create(temporary)
	if err != nil {
		return fmt.Errorf("copy program: %w", err)
	}
	_, err = io.Copy(out, in)
	err = errors.Join(err, out.Sync(), out.Close())
	if err == nil {
		err = os.Rename(temporary, target)
	}
	if err != nil {
		os.Remove(temporary)
		return fmt.Errorf("copy program: %w", err)
	}
	return nil
}

// State says whether the service is there. Normal users may ask.
type State int

const (
	NotInstalled State = iota
	Stopped
	Running
)

func Query() (State, error) {
	// mgr.Connect asks for more rights than normal users have.
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return NotInstalled, fmt.Errorf("open service manager: %w", err)
	}
	defer windows.CloseServiceHandle(manager)
	name, err := windows.UTF16PtrFromString(Name)
	if err != nil {
		return NotInstalled, err
	}
	service, err := windows.OpenService(manager, name, windows.SERVICE_QUERY_STATUS)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return NotInstalled, nil
	}
	if err != nil {
		return NotInstalled, fmt.Errorf("open service: %w", err)
	}
	defer windows.CloseServiceHandle(service)
	var status windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(service, &status); err != nil {
		return NotInstalled, fmt.Errorf("read service state: %w", err)
	}
	if status.CurrentState == windows.SERVICE_RUNNING {
		return Running, nil
	}
	return Stopped, nil
}
