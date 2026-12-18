package shell

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procGetGuiResources = moduser32.NewProc("GetGuiResources")

// userObjects counts the icons, windows and menus this process holds.
func userObjects() int {
	count, _, _ := procGetGuiResources.Call(uintptr(windows.CurrentProcess()), 1)
	return int(count)
}

func picture(t *testing.T, shade uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for i := range 32 {
		img.Set(i, i, color.RGBA{R: shade, A: 255})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestStructSizesMatchWindows(t *testing.T) {
	if got := unsafe.Sizeof(notifyIconData{}); got != 976 {
		t.Errorf("notifyIconData is %d bytes, want 976", got)
	}
	if got := unsafe.Sizeof(windowClass{}); got != 80 {
		t.Errorf("windowClass is %d bytes, want 80", got)
	}
}

// TestIconRunsWithoutLeakingAndStopsOnCancel shows a real icon for a moment.
func TestIconRunsWithoutLeakingAndStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	icon := NewNotifyIcon(Options{})
	done := make(chan error, 1)
	go func() { done <- icon.Run(ctx) }()

	settle := func() {
		t.Helper()
		ran := make(chan struct{})
		icon.enqueue(func() { close(ran) })
		// The window may not exist yet; keep nudging until the loop runs.
		for {
			select {
			case <-ran:
				return
			case err := <-done:
				t.Fatalf("Run ended early: %v", err)
			case <-time.After(20 * time.Millisecond):
				icon.post(wmRunTasks)
			}
		}
	}

	icon.SetIcon(picture(t, 0))
	settle()
	before := userObjects()
	for i := range 300 {
		icon.SetIcon(picture(t, uint8(i)))
	}
	settle()
	if grown := userObjects() - before; grown > 50 { // Windows opens about ten of its own
		t.Errorf("300 icon changes left %d more handles open", grown)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop when cancelled")
	}
	icon.SetTooltip("after the end") // must not block or crash
}

func TestBadPictureKeepsCurrentIcon(t *testing.T) {
	var h iconHandle
	if _, err := h.replace(picture(t, 1)); err != nil {
		t.Fatal(err)
	}
	defer destroyIcon(h.handle)
	current := h.handle
	for _, bad := range [][]byte{nil, []byte("not a png")} {
		if _, err := h.replace(bad); err == nil {
			t.Errorf("replace(%q) succeeded", bad)
		}
	}
	if h.handle != current {
		t.Error("a bad picture replaced the current icon")
	}
}

func TestCopyUTF16CutsAtWholeCharacters(t *testing.T) {
	dst := []uint16{9, 9, 9, 9, 9}
	copyUTF16(dst, "abc😀") // the emoji needs two units, only one is left
	if got := windows.UTF16ToString(dst); got != "abc" {
		t.Fatalf("got %q, want %q", got, "abc")
	}
	copyUTF16(dst, "x")
	if got := windows.UTF16ToString(dst); got != "x" {
		t.Fatalf("got %q, want the old text cleared", got)
	}
}

// Windows also announces the taskbar when display scaling changes. The icon
// then still exists and cannot be added a second time.
func TestIconStaysLiveWhenTheTaskbarIsAnnouncedAgain(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	icon := NewNotifyIcon(Options{})
	done := make(chan error, 1)
	go func() { done <- icon.Run(ctx) }()
	defer func() { cancel(); <-done }()
	added := func() bool {
		answer := make(chan bool, 1)
		icon.enqueue(func() { answer <- icon.added })
		select {
		case state := <-answer:
			return state
		case <-time.After(5 * time.Second):
			t.Fatal("the icon does not react")
			return false
		}
	}
	icon.SetIcon(picture(t, 9))
	if !added() {
		t.Skip("there is no taskbar here")
	}
	icon.post(icon.taskbarCreated)
	if !added() {
		t.Fatal("the icon no longer updates")
	}
}
