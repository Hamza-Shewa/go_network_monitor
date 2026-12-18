package process

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"usage_monitor/internal/domain/traffic"
)

func TestOwnProcess(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	app := NewNames().App(uint32(os.Getpid()))
	if want := traffic.AppFromPath(path); app != want {
		t.Fatalf("App = %+v, want %+v", app, want)
	}
}

// TestKernelPathOfThisMachine checks that a start event and a lookup lead to the
// same app, because the app ID is the path.
func TestKernelPathOfThisMachine(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	file, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(file)
	const volumeNameNT = 2
	buffer := make([]uint16, windows.MAX_LONG_PATH)
	if _, err := windows.GetFinalPathNameByHandle(file, &buffer[0], uint32(len(buffer)), volumeNameNT); err != nil {
		t.Fatal(err)
	}
	kernelPath := windows.UTF16ToString(buffer)
	if !strings.HasPrefix(kernelPath, `\Device\`) {
		t.Fatalf("kernel path = %q", kernelPath)
	}

	n := NewNames()
	n.Started(10, kernelPath)
	if app, want := n.App(10), traffic.AppFromPath(path); app.ID != want.ID {
		t.Fatalf("App = %+v for %s, want %+v", app, kernelPath, want)
	}
}

func TestUnknownProcess(t *testing.T) {
	// Process IDs are multiples of 4 and never get this high.
	if app := NewNames().App(0xFFFFFFF0); app.ID != traffic.UnknownApp {
		t.Fatalf("App = %+v, want unknown", app)
	}
}

func TestFileDescription(t *testing.T) {
	windowsDir, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		t.Fatal(err)
	}
	// The text depends on the language of Windows.
	if got := fileDescription(filepath.Join(windowsDir, "System32", "svchost.exe")); cleanDescription(got) == "" {
		t.Fatalf("svchost.exe has description %q", got)
	}

	plain := filepath.Join(t.TempDir(), "plain.exe")
	if err := os.WriteFile(plain, []byte("not a program"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{plain, plain + ".missing"} {
		if got := fileDescription(path); got != "" {
			t.Errorf("fileDescription(%s) = %q, want none", path, got)
		}
	}
}
