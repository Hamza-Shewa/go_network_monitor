package pipeapi

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestPipeAccessForNormalUsers checks the rule that matters most for a pipe
// owned by a privileged service: users may ask, but not answer in its name.
func TestPipeAccessForNormalUsers(t *testing.T) {
	if windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("administrators are allowed to do everything; run this without elevation")
	}
	pipe := fmt.Sprintf(`\\.\pipe\usage_monitor_test_access_%d`, os.Getpid())
	listener, err := Listen(pipe)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	if second, err := Listen(pipe); err == nil {
		second.Close()
		t.Error("a second server could listen on the same pipe")
	}
	name, err := windows.UTF16PtrFromString(pipe)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX, windows.PIPE_TYPE_BYTE, windows.PIPE_UNLIMITED_INSTANCES, 4096, 4096, 0, nil)
	if err == nil {
		windows.CloseHandle(handle)
	}
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Errorf("adding a pipe instance = %v, want access denied", err)
	}

	for _, tt := range []struct {
		name    string
		rights  uint32
		allowed bool
	}{
		{"reading and writing", 0x12019b, true},
		{"creating an instance", 0x4, false},
		{"changing the rules", windows.WRITE_DAC, false},
		{"taking ownership", windows.WRITE_OWNER, false},
	} {
		if got := allowed(t, pipeAccess, tt.rights); got != tt.allowed {
			t.Errorf("%s: allowed = %v, want %v", tt.name, got, tt.allowed)
		}
	}
}

var procAccessCheck = windows.NewLazySystemDLL("advapi32.dll").NewProc("AccessCheck")

// allowed asks Windows whether this process would get the rights on a pipe that
// the system owns.
func allowed(t *testing.T, access string, rights uint32) bool {
	t.Helper()
	descriptor, err := windows.SecurityDescriptorFromString("O:SYG:SY" + access)
	if err != nil {
		t.Fatal(err)
	}
	var token windows.Token
	if err := windows.DuplicateTokenEx(processToken(t), windows.TOKEN_QUERY, nil, windows.SecurityIdentification, windows.TokenImpersonation, &token); err != nil {
		t.Fatal(err)
	}
	defer token.Close()

	var mapping [4]uint32 // only needed for generic rights
	var privileges [1024]byte
	size := uint32(len(privileges))
	var granted, ok uint32
	result, _, err := procAccessCheck.Call(uintptr(unsafe.Pointer(descriptor)), uintptr(token), uintptr(rights),
		uintptr(unsafe.Pointer(&mapping)), uintptr(unsafe.Pointer(&privileges)), uintptr(unsafe.Pointer(&size)),
		uintptr(unsafe.Pointer(&granted)), uintptr(unsafe.Pointer(&ok)))
	if result == 0 {
		t.Fatalf("AccessCheck: %v", err)
	}
	return ok != 0
}

func processToken(t *testing.T) windows.Token {
	t.Helper()
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE, &token); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { token.Close() })
	return token
}
