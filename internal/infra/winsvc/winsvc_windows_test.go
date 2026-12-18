package winsvc

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

// control plays the part of the Windows service manager.
type control struct {
	requests chan svc.ChangeRequest
	changes  chan svc.Status
	exit     chan uint32
}

func startHost(work Work) *control {
	c := &control{make(chan svc.ChangeRequest), make(chan svc.Status, 10), make(chan uint32, 1)}
	go func() {
		_, code := (&host{work: work}).Execute(nil, c.requests, c.changes)
		c.exit <- code
	}()
	return c
}

func (c *control) expect(t *testing.T, want svc.State) svc.Status {
	t.Helper()
	select {
	case got := <-c.changes:
		if got.State != want {
			t.Fatalf("state = %d, want %d", got.State, want)
		}
		return got
	case <-time.After(5 * time.Second):
		t.Fatalf("no state %d", want)
	}
	return svc.Status{}
}

func (c *control) exitCode(t *testing.T) uint32 {
	t.Helper()
	select {
	case code := <-c.exit:
		return code
	case <-time.After(5 * time.Second):
		t.Fatal("the service did not end")
	}
	return 0
}

func TestServiceRunsAndStopsCleanly(t *testing.T) {
	saved := false
	release := make(chan struct{})
	c := startHost(func(ctx context.Context, ready func()) error {
		<-release
		ready()
		ready() // again after a recovery
		<-ctx.Done()
		saved = true
		return nil
	})
	c.expect(t, svc.StartPending)
	close(release) // Running only after the work says it is ready
	if status := c.expect(t, svc.Running); status.Accepts&svc.AcceptStop == 0 || status.Accepts&svc.AcceptShutdown == 0 {
		t.Fatalf("accepts = %b, want stop and shutdown", status.Accepts)
	}
	c.requests <- svc.ChangeRequest{Cmd: svc.Interrogate}
	c.expect(t, svc.Running)
	c.requests <- svc.ChangeRequest{Cmd: svc.Stop}
	c.expect(t, svc.StopPending)
	if code := c.exitCode(t); code != 0 || !saved {
		t.Fatalf("exit code %d, finished work: %v", code, saved)
	}
}

func TestFailureGivesAnExitCodeSoWindowsRestartsIt(t *testing.T) {
	c := startHost(func(context.Context, func()) error { return errors.New("no database") })
	if code := c.exitCode(t); code == 0 {
		t.Fatal("exit code 0 hides the failure")
	}
}

func TestStopBeforeReady(t *testing.T) {
	c := startHost(func(ctx context.Context, ready func()) error {
		<-ctx.Done()
		ready() // too late; must not report Running again
		time.Sleep(50 * time.Millisecond)
		return nil
	})
	c.expect(t, svc.StartPending)
	c.requests <- svc.ChangeRequest{Cmd: svc.Shutdown}
	c.expect(t, svc.StopPending)
	if code := c.exitCode(t); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if len(c.changes) != 0 {
		t.Fatalf("reported %+v while stopping", <-c.changes)
	}
}

func TestRunRefusesOutsideAService(t *testing.T) {
	if err := Run(nil); err == nil {
		t.Fatal("Run accepted a normal process")
	}
}

func TestSecureFolderRefusesFoldersMadeByUsers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "planted")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("folders made here belong to the administrators; run this without elevation")
	}
	if err := SecureFolder(path); !errors.Is(err, ErrUntrustedFolder) {
		t.Fatalf("err = %v, want ErrUntrustedFolder", err)
	}
}

func TestSecureFolderRefusesLinks(t *testing.T) {
	dir := t.TempDir()
	target, link := filepath.Join(dir, "target"), filepath.Join(dir, "link")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	// A junction needs no special rights, so any user could plant one.
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	// The owner is trusted here, so only the link itself is wrong.
	anyone := func(*windows.SID) bool { return true }
	if err := secureFolder(link, folderAccess, anyone); !errors.Is(err, ErrUntrustedFolder) {
		t.Fatalf("err = %v, want ErrUntrustedFolder", err)
	}
}

// TestSecureFolderRules checks creation and reuse. Giving a folder to the
// administrators needs admin rights, so the owner is left to Windows here.
func TestSecureFolderRules(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data")
	const rules = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;OW)"
	if err := secureFolder(path, rules, nil); err != nil {
		t.Fatal(err)
	}
	info, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.String(); got != "D:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;OW)" && got != rules {
		t.Fatalf("rules = %s: users must have no access", got)
	}

	// Reusing a trusted folder puts changed rules right again.
	open, err := windows.SecurityDescriptorFromString("D:(A;OICI;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := open.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	if err := secureFolder(path, rules, func(*windows.SID) bool { return true }); err != nil {
		t.Fatal(err)
	}
	info, err = windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(info.String(), ";;;WD)") {
		t.Fatalf("rules = %s: everyone still has access", info)
	}
}

func TestQueryWorksForNormalUsers(t *testing.T) {
	if _, err := Query(); err != nil {
		t.Fatal(err)
	}
}

func TestCommandLineIsQuoted(t *testing.T) {
	if got := commandLine(`C:\Program Files\UsageMonitor\usage_monitor.exe`); got != `"C:\Program Files\UsageMonitor\usage_monitor.exe" service` {
		t.Fatalf("got %s", got)
	}
}

func content(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestReplaceProgram(t *testing.T) {
	dir := t.TempDir()
	source, target := filepath.Join(dir, "new"), filepath.Join(dir, "app.exe")
	os.WriteFile(source, []byte("version 2"), 0o644)
	os.WriteFile(target, []byte("version 1 is longer"), 0o644)
	putBack, err := replaceProgram(source, target)
	if err != nil {
		t.Fatal(err)
	}
	if got := content(t, target); got != "version 2" {
		t.Fatalf("target = %q", got)
	}
	if err := putBack(); err != nil {
		t.Fatal(err)
	}
	if got := content(t, target); got != "version 1 is longer" {
		t.Fatalf("after going back, target = %q", got)
	}
	if _, err := replaceProgram(filepath.Join(dir, "missing"), target); err == nil {
		t.Fatal("copying a missing file succeeded")
	}
	if got := content(t, target); got != "version 1 is longer" {
		t.Fatalf("a failed copy changed the target to %q", got)
	}
	if err := deleteRetired(target); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Fatalf("left files behind: %v", entries)
	}
}

// fakeService runs the program file at its path, as Windows would.
type fakeService struct {
	program string
	broken  string // a version that ends right after starting
	// faster is a version that the restart rules start before we do.
	faster  string
	state   svc.State
	running string
}

func (f *fakeService) Query() (svc.Status, error) { return svc.Status{State: f.state}, nil }

func (f *fakeService) Control(svc.Cmd) (svc.Status, error) {
	f.state, f.running = svc.Stopped, ""
	return svc.Status{State: f.state}, nil
}

func (f *fakeService) Start(...string) error {
	if f.faster != "" {
		f.state, f.running, f.faster = svc.Running, f.faster, ""
	}
	if f.state != svc.Stopped {
		return windows.ERROR_SERVICE_ALREADY_RUNNING
	}
	version, err := os.ReadFile(f.program)
	if err != nil {
		return err
	}
	if string(version) != f.broken {
		f.state, f.running = svc.Running, string(version)
	}
	return nil
}

func TestAFailedUpdateGoesBackToTheOldVersion(t *testing.T) {
	dir := t.TempDir()
	source, target := filepath.Join(dir, "new"), filepath.Join(dir, "app.exe")
	os.WriteFile(source, []byte("version 2"), 0o644)
	os.WriteFile(target, []byte("version 1"), 0o644)
	service := &fakeService{program: target, broken: "version 2", state: svc.Stopped}

	putBack, err := replaceProgram(source, target)
	if err != nil {
		t.Fatal(err)
	}
	failure := start(service)
	if failure == nil {
		t.Fatal("a version that ends right away counts as started")
	}
	if err := goBack(service, putBack, failure); err == nil || err.Error() != failure.Error() {
		t.Fatalf("err = %v, want only the first failure: %v", err, failure)
	}
	if service.running != "version 1" {
		t.Fatalf("running %q, want version 1", service.running)
	}

	// Going back can fail too, and must say so.
	err = goBack(service, func() error { return errors.New("file is gone") }, failure)
	if !errors.Is(err, failure) || !strings.Contains(err.Error(), "file is gone") {
		t.Fatalf("err = %v, want both failures", err)
	}
}

func TestStartReplacesWhatTheRestartRulesStarted(t *testing.T) {
	target := filepath.Join(t.TempDir(), "app.exe")
	os.WriteFile(target, []byte("version 2"), 0o644)
	service := &fakeService{program: target, state: svc.Stopped, faster: "version 1"}
	if err := start(service); err != nil {
		t.Fatal(err)
	}
	if service.running != "version 2" {
		t.Fatalf("running %q, want version 2", service.running)
	}
}

// startCopy runs a copy of this test program that waits to be killed.
func startCopy(t *testing.T, program string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := copyFile(self, program); err != nil {
		t.Fatal(err)
	}
	command := exec.Command(program, "-test.run=TestHelperWaits")
	command.Env = append(os.Environ(), "WINSVC_TEST_WAIT=1")
	input, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		input.Close() // ends the copy
		command.Wait()
	})
}

func TestHelperWaits(t *testing.T) {
	if os.Getenv("WINSVC_TEST_WAIT") == "" {
		t.Skip("only runs as a helper")
	}
	io.Copy(io.Discard, os.Stdin)
}

func TestReplaceProgramThatRuns(t *testing.T) {
	dir := t.TempDir()
	source, target := filepath.Join(dir, "new"), filepath.Join(dir, "app.exe")
	os.WriteFile(source, []byte("version 2"), 0o644)
	startCopy(t, target)
	putBack, err := replaceProgram(source, target)
	if err != nil {
		t.Fatal(err)
	}
	if got := content(t, target); got != "version 2" {
		t.Fatalf("target holds %d bytes, want the new version", len(got))
	}
	if err := putBack(); err != nil {
		t.Fatal(err)
	}
	if got := content(t, target); len(got) < 1000 {
		t.Fatalf("after going back, target = %q", got)
	}
}

// A program that runs during the removal is deleted at the next restart. A
// version installed before that restart must survive it, so nothing may stay
// behind under the program's own name.
func TestRemoveProgramThatRunsFreesItsName(t *testing.T) {
	folder := t.TempDir()
	program := filepath.Join(folder, programFile)
	startCopy(t, program)
	if err := removeProgram(folder); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(program); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the program kept its name: %v", err)
	}
}

func TestRemoveProgramKeepsHistory(t *testing.T) {
	folder := t.TempDir()
	history := filepath.Join(folder, "data", "history.db")
	os.Mkdir(filepath.Dir(history), 0o755)
	os.WriteFile(history, []byte("x"), 0o644)
	os.WriteFile(filepath.Join(folder, programFile), []byte("x"), 0o644)
	if err := removeProgram(folder); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(history); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(folder); len(entries) != 1 {
		t.Fatalf("left behind: %v", entries)
	}
}

func TestDataIsWhereOnlyAdministratorsCreateFolders(t *testing.T) {
	data, err := DataFolder()
	if err != nil {
		t.Fatal(err)
	}
	programFiles, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(data, programFiles+`\`) {
		t.Fatalf("data folder %s is not in %s", data, programFiles)
	}
}

func TestGoingBackToNothingKeepsTheNewVersion(t *testing.T) {
	dir := t.TempDir()
	source, target := filepath.Join(dir, "new"), filepath.Join(dir, "app.exe")
	os.WriteFile(source, []byte("version 2"), 0o644)
	putBack, err := replaceProgram(source, target)
	if err != nil {
		t.Fatal(err)
	}
	if err := putBack(); err != nil {
		t.Fatal(err)
	}
	if got := content(t, target); got != "version 2" {
		t.Fatalf("target = %q", got)
	}
}
