package winsvc

import (
	"context"
	"errors"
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

func TestCopyFileReplacesTarget(t *testing.T) {
	dir := t.TempDir()
	source, target := filepath.Join(dir, "new"), filepath.Join(dir, "app.exe")
	os.WriteFile(source, []byte("version 2"), 0o644)
	os.WriteFile(target, []byte("version 1 is longer"), 0o644)
	if err := copyFile(source, target); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(target); string(data) != "version 2" {
		t.Fatalf("target = %q", data)
	}
	if err := copyFile(filepath.Join(dir, "missing"), target); err == nil {
		t.Fatal("copying a missing file succeeded")
	}
	if data, _ := os.ReadFile(target); string(data) != "version 2" {
		t.Fatalf("a failed copy changed the target to %q", data)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Fatalf("left files behind: %v", entries)
	}
}
