package winsvc

import (
	"errors"
	"fmt"
	"io"
	"log"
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
//
// It is not in ProgramData, the usual place, because every user may create and
// rename folders there. Someone could put a folder of theirs in our place, keep
// it open, and later lead the service, which may write anywhere, to other files.
// In Program Files only administrators can create folders.
func DataFolder() (string, error) {
	folder, err := installFolder()
	if err != nil {
		return "", err
	}
	return filepath.Join(folder, "data"), nil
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
func Install() (err error) {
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
	if err := os.MkdirAll(folder, 0o755); err != nil { // inherits the rules of Program Files
		return fmt.Errorf("create %s: %w", folder, err)
	}
	if err := SecureFolder(data); err != nil {
		return err
	}

	manager, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("open service manager: %w", err)
	}
	defer manager.Disconnect()

	putBack := func() error { return nil }
	service, err := manager.OpenService(Name)
	switch {
	case err == nil:
		defer service.Close()
		// A failed update must not leave recording off.
		existing := service
		defer func() {
			if err != nil {
				err = goBack(existing, putBack, err)
			}
		}()
		if err := stop(service); err != nil {
			return err
		}
	case !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST):
		return fmt.Errorf("open service: %w", err)
	}
	target := filepath.Join(folder, programFile)
	if !strings.EqualFold(source, target) {
		if putBack, err = replaceProgram(source, target); err != nil {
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

	if err := start(service); err != nil {
		return err
	}
	return deleteRetired(target) // the new version works
}

// controller is the part of mgr.Service that starts and stops.
type controller interface {
	Query() (svc.Status, error)
	Control(svc.Cmd) (svc.Status, error)
	Start(args ...string) error
}

// goBack starts the version from before a failed update and returns the failure,
// together with whatever goes wrong now.
func goBack(service controller, putBack func() error, failure error) error {
	// The new version may be starting still, and the old one may be stopping
	// still. Neither may hold up the rest.
	stopErr := stop(service)
	err := putBack()
	if err == nil {
		err = start(service)
	}
	if err != nil {
		return fmt.Errorf("%w (and the version from before is not running: %v)", failure, errors.Join(stopErr, err))
	}
	return failure
}

func start(service controller) error {
	err := service.Start()
	if errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		// The restart rules were faster, perhaps with the program from before.
		if err := stop(service); err != nil {
			return err
		}
		err = service.Start()
	}
	if err != nil {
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
	if deleteHistory {
		data, err := DataFolder()
		if err != nil {
			return err
		}
		if err := os.RemoveAll(data); err != nil {
			return fmt.Errorf("delete history: %w", err)
		}
	}
	return removeProgram(folder)
}

// retire moves a program out of the way, for deleteRetired to delete. Windows does
// not delete a program that runs, but lets it be renamed. It gets a name of its
// own, so that a deletion at the next restart cannot hit a newer version
// installed in the meantime. putBack undoes the move.
func retire(program string) (putBack func() error, err error) {
	aside := fmt.Sprintf("%s.old-%d", program, time.Now().UnixNano())
	if err := os.Rename(program, aside); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return func() error { return nil }, nil
		}
		return nil, fmt.Errorf("replace %s: %w", program, err)
	}
	return func() error { return os.Rename(aside, program) }, nil
}

// replaceProgram puts a copy of source at target, also while target runs. The
// old version is kept until deleteRetired, and putBack returns to it.
func replaceProgram(source, target string) (putBack func() error, err error) {
	nothing := func() error { return nil }
	fresh := target + ".new"
	if err := copyFile(source, fresh); err != nil {
		return nothing, err
	}
	_, missing := os.Stat(target)
	restore, err := retire(target)
	if err == nil {
		if err = os.Rename(fresh, target); err != nil {
			err = errors.Join(fmt.Errorf("replace %s: %w", target, err), restore())
		}
	}
	if err != nil {
		os.Remove(fresh)
		return nothing, err
	}
	if missing != nil {
		return nothing, nil // the new version is better than none
	}
	return func() error {
		if _, err := retire(target); err != nil { // the new version may still run
			return err
		}
		return restore()
	}, nil
}

// deleteRetired deletes old versions, now or at the next restart.
func deleteRetired(program string) error {
	old, err := filepath.Glob(program + ".old-*")
	if err != nil {
		return err
	}
	for _, path := range old {
		if os.Remove(path) == nil {
			continue
		}
		if err := deleteAtRestart(path); err != nil {
			log.Printf("old version stays behind: %v", err)
		}
	}
	return nil
}

func deleteAtRestart(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(name, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT); err != nil {
		return fmt.Errorf("delete %s at the next restart: %w", path, err)
	}
	return nil
}

// removeProgram deletes the program. Its folder goes too, unless history is left
// in it.
func removeProgram(folder string) error {
	program := filepath.Join(folder, programFile)
	if _, err := retire(program); err != nil {
		return err
	}
	if err := deleteRetired(program); err != nil {
		return err
	}
	if err := os.Remove(folder); err != nil && !errors.Is(err, os.ErrNotExist) {
		// Windows ignores this when the folder is not empty at the restart.
		if err := deleteAtRestart(folder); err != nil {
			log.Printf("folder stays behind: %v", err)
		}
	}
	return nil
}

func stop(service controller) error {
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

func waitFor(service controller, want svc.State) error {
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

// copyFile leaves nothing behind when it fails.
func copyFile(source, target string) error {
	in, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("read program: %w", err)
	}
	defer in.Close()
	out, err := os.Create(target)
	if err != nil {
		return fmt.Errorf("copy program: %w", err)
	}
	_, err = io.Copy(out, in)
	if err = errors.Join(err, out.Sync(), out.Close()); err != nil {
		os.Remove(target)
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
