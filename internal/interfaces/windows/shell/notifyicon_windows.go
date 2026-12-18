package shell

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	moduser32  = windows.NewLazySystemDLL("user32.dll")
	modshell32 = windows.NewLazySystemDLL("shell32.dll")

	procRegisterClassEx          = moduser32.NewProc("RegisterClassExW")
	procUnregisterClass          = moduser32.NewProc("UnregisterClassW")
	procCreateWindowEx           = moduser32.NewProc("CreateWindowExW")
	procDestroyWindow            = moduser32.NewProc("DestroyWindow")
	procDefWindowProc            = moduser32.NewProc("DefWindowProcW")
	procGetMessage               = moduser32.NewProc("GetMessageW")
	procTranslateMessage         = moduser32.NewProc("TranslateMessage")
	procDispatchMessage          = moduser32.NewProc("DispatchMessageW")
	procPostMessage              = moduser32.NewProc("PostMessageW")
	procPostQuitMessage          = moduser32.NewProc("PostQuitMessage")
	procRegisterWindowMessage    = moduser32.NewProc("RegisterWindowMessageW")
	procCreateIconFromResourceEx = moduser32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon              = moduser32.NewProc("DestroyIcon")
	procCreatePopupMenu          = moduser32.NewProc("CreatePopupMenu")
	procAppendMenu               = moduser32.NewProc("AppendMenuW")
	procTrackPopupMenu           = moduser32.NewProc("TrackPopupMenu")
	procDestroyMenu              = moduser32.NewProc("DestroyMenu")
	procSetForegroundWindow      = moduser32.NewProc("SetForegroundWindow")
	procGetCursorPos             = moduser32.NewProc("GetCursorPos")
	procShellNotifyIcon          = modshell32.NewProc("Shell_NotifyIconW")
)

const (
	wmDestroy     = 0x0002
	wmClose       = 0x0010
	wmNull        = 0x0000
	wmContextMenu = 0x007B
	wmCallback    = 0x8001 // WM_APP+1: something happened on the icon
	wmRunTasks    = 0x8002 // WM_APP+2: run queued tasks

	ninSelect           = 0x0400
	ninKeySelect        = 0x0401
	ninBalloonUserClick = 0x0405

	nimAdd        = 0
	nimModify     = 1
	nimDelete     = 2
	nimSetVersion = 4

	nifMessage = 0x01
	nifIcon    = 0x02
	nifTip     = 0x04
	nifInfo    = 0x10
	nifShowTip = 0x80

	niifInfo             = 0x1
	niifRespectQuietTime = 0x80
	notifyIconVersion4   = 4

	mfString    = 0x000
	mfGrayed    = 0x001
	mfSeparator = 0x800

	tpmRightButton = 0x0002
	tpmNoNotify    = 0x0080
	tpmReturnCmd   = 0x0100

	iconResourceVersion = 0x00030000
)

// notifyIconData is NOTIFYICONDATAW.
type notifyIconData struct {
	size            uint32
	window          windows.HWND
	id              uint32
	flags           uint32
	callbackMessage uint32
	icon            windows.Handle
	tip             [128]uint16
	state           uint32
	stateMask       uint32
	info            [256]uint16
	version         uint32
	infoTitle       [64]uint16
	infoFlags       uint32
	guid            windows.GUID
	balloonIcon     windows.Handle
}

// windowClass is WNDCLASSEXW.
type windowClass struct {
	size       uint32
	style      uint32
	wndProc    uintptr
	clsExtra   int32
	wndExtra   int32
	instance   windows.Handle
	icon       windows.Handle
	cursor     windows.Handle
	background windows.Handle
	menuName   *uint16
	className  *uint16
	iconSmall  windows.Handle
}

type point struct{ x, y int32 }

type message struct {
	window  windows.HWND
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
	private uint32
}

// NotifyIcon is an icon in the notification area. Its setters may be called
// from any goroutine, before and while Run is running.
type NotifyIcon struct {
	options Options

	mu     sync.Mutex
	window windows.HWND
	tasks  []func()
	closed bool

	// Owned by the message loop.
	data           notifyIconData
	picture        iconHandle
	added          bool
	taskbarCreated uint32
}

func NewNotifyIcon(options Options) *NotifyIcon {
	return &NotifyIcon{options: options}
}

// SetIcon shows a square PNG picture.
func (n *NotifyIcon) SetIcon(png []byte) {
	n.enqueue(func() {
		previous, err := n.picture.replace(png)
		if err != nil {
			return // keep showing the current picture
		}
		n.data.icon = n.picture.handle
		n.update(nifIcon)
		// Only now is the shell done with the old handle.
		destroyIcon(previous)
	})
}

// SetTooltip sets the hover text. Windows shows at most 127 characters.
func (n *NotifyIcon) SetTooltip(text string) {
	n.enqueue(func() {
		copyUTF16(n.data.tip[:], text)
		n.update(nifTip | nifShowTip)
	})
}

// ShowMessage pops up a message.
func (n *NotifyIcon) ShowMessage(title, text string) {
	n.enqueue(func() {
		copyUTF16(n.data.infoTitle[:], title)
		copyUTF16(n.data.info[:], text)
		n.data.infoFlags = niifInfo | niifRespectQuietTime
		n.update(nifInfo)
		clear(n.data.info[:])
	})
}

// Run shows the icon and blocks until ctx is cancelled.
func (n *NotifyIcon) Run(ctx context.Context) error {
	// A window belongs to the thread that created it.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	unregister, err := n.createWindow()
	if err != nil {
		return err
	}
	defer unregister()
	stop := context.AfterFunc(ctx, func() { n.post(wmClose) })
	defer stop()

	n.data.size = uint32(unsafe.Sizeof(n.data))
	n.data.window = n.window
	n.data.id = 1
	n.data.callbackMessage = wmCallback
	n.add()
	n.runTasks()

	var m message
	for {
		result, _, err := procGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		switch int32(result) {
		case 0:
			return nil
		case -1:
			n.cleanUp()
			return fmt.Errorf("read window message: %w", err)
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (n *NotifyIcon) createWindow() (unregister func(), err error) {
	var instance windows.Handle
	if err := windows.GetModuleHandleEx(0, nil, &instance); err != nil {
		return nil, fmt.Errorf("get module handle: %w", err)
	}
	className := windows.StringToUTF16Ptr("usage_monitor_notify_icon")
	class := windowClass{
		wndProc:   windows.NewCallback(n.windowProc),
		instance:  instance,
		className: className,
	}
	class.size = uint32(unsafe.Sizeof(class))
	if atom, _, err := procRegisterClassEx.Call(uintptr(unsafe.Pointer(&class))); atom == 0 {
		return nil, fmt.Errorf("register window class: %w", err)
	}

	unregister = func() {
		procUnregisterClass.Call(uintptr(unsafe.Pointer(className)), uintptr(instance))
	}

	// Explorer announces a restarted taskbar so that icons can return.
	created, _, _ := procRegisterWindowMessage.Call(uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("TaskbarCreated"))))
	n.taskbarCreated = uint32(created)

	// A normal, never shown window: message-only windows miss that broadcast.
	window, _, err := procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(className)), 0, 0, 0, 0, 0, 0, 0, uintptr(instance), 0)
	if window == 0 {
		unregister()
		return nil, fmt.Errorf("create window: %w", err)
	}

	n.mu.Lock()
	n.window = windows.HWND(window)
	n.mu.Unlock()
	return unregister, nil
}

func (n *NotifyIcon) windowProc(window windows.HWND, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmRunTasks:
		n.runTasks()
		return 0
	case wmCallback:
		switch uint32(lParam) & 0xFFFF {
		case ninSelect, ninKeySelect:
			if n.options.Activate != nil {
				n.options.Activate()
			} else {
				n.showMenu()
			}
		case wmContextMenu:
			n.showMenu()
		case ninBalloonUserClick:
			if n.options.MessageClicked != nil {
				n.options.MessageClicked()
			}
		}
		return 0
	case wmDestroy:
		n.cleanUp()
		procPostQuitMessage.Call(0)
		return 0
	case n.taskbarCreated:
		// The icon still exists when only the display scaling changed, and then
		// cannot be added again.
		procShellNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(&n.data)))
		n.added = false
		n.add()
		return 0
	}
	result, _, _ := procDefWindowProc.Call(uintptr(window), uintptr(msg), wParam, lParam)
	return result
}

func (n *NotifyIcon) cleanUp() {
	n.mu.Lock()
	n.closed = true
	n.tasks = nil
	n.mu.Unlock()

	if n.added {
		procShellNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(&n.data)))
		n.added = false
	}
	destroyIcon(n.picture.handle)
	n.picture.handle = 0
}

func (n *NotifyIcon) add() {
	n.data.flags = nifMessage | nifTip | nifShowTip
	if n.data.icon != 0 {
		n.data.flags |= nifIcon
	}
	if ok, _, _ := procShellNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(&n.data))); ok == 0 {
		return // the taskbar is not ready; update or TaskbarCreated tries again
	}
	n.added = true
	n.data.version = notifyIconVersion4
	procShellNotifyIcon.Call(nimSetVersion, uintptr(unsafe.Pointer(&n.data)))
}

func (n *NotifyIcon) update(flags uint32) {
	if !n.added {
		n.add()
		if !n.added {
			return
		}
	}
	n.data.flags = flags
	procShellNotifyIcon.Call(nimModify, uintptr(unsafe.Pointer(&n.data)))
}

func (n *NotifyIcon) showMenu() {
	if n.options.Menu == nil {
		return
	}
	items := n.options.Menu()
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	for i, item := range items {
		if item.Title == "" {
			procAppendMenu.Call(menu, mfSeparator, 0, 0)
			continue
		}
		title, err := windows.UTF16PtrFromString(item.Title)
		if err != nil {
			continue
		}
		flags := uintptr(mfString)
		if item.Click == nil {
			flags |= mfGrayed
		}
		procAppendMenu.Call(menu, flags, uintptr(i+1), uintptr(unsafe.Pointer(title)))
	}

	var at point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&at)))
	// Without these two calls the menu stays open when the user clicks away.
	procSetForegroundWindow.Call(uintptr(n.window))
	chosen, _, _ := procTrackPopupMenu.Call(menu, tpmRightButton|tpmNoNotify|tpmReturnCmd, uintptr(at.x), uintptr(at.y), 0, uintptr(n.window), 0)
	n.post(wmNull)

	if index := int(chosen) - 1; index >= 0 && index < len(items) && items[index].Click != nil {
		items[index].Click()
	}
}

// enqueue hands work to the message loop. It is dropped after Run has ended.
func (n *NotifyIcon) enqueue(task func()) {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return
	}
	n.tasks = append(n.tasks, task)
	n.mu.Unlock()
	n.post(wmRunTasks)
}

func (n *NotifyIcon) runTasks() {
	n.mu.Lock()
	tasks := n.tasks
	n.tasks = nil
	n.mu.Unlock()
	for _, task := range tasks {
		task()
	}
}

func (n *NotifyIcon) post(msg uint32) {
	n.mu.Lock()
	window, closed := n.window, n.closed
	n.mu.Unlock()
	if window != 0 && !closed {
		procPostMessage.Call(uintptr(window), uintptr(msg), 0, 0)
	}
}

// iconHandle owns one Windows icon. Every handle must be destroyed: a process
// may hold only 10,000, and the tray picture changes about once a second.
type iconHandle struct {
	handle windows.Handle
}

// replace loads a PNG and returns the previous handle for the caller to
// destroy once nothing shows it any more.
func (h *iconHandle) replace(png []byte) (previous windows.Handle, err error) {
	if len(png) == 0 {
		return 0, errors.New("empty icon")
	}
	handle, _, err := procCreateIconFromResourceEx.Call(uintptr(unsafe.Pointer(&png[0])), uintptr(len(png)), 1, iconResourceVersion, 0, 0, 0)
	if handle == 0 {
		return 0, fmt.Errorf("create icon: %w", err)
	}
	previous, h.handle = h.handle, windows.Handle(handle)
	return previous, nil
}

func destroyIcon(handle windows.Handle) {
	if handle != 0 {
		procDestroyIcon.Call(uintptr(handle))
	}
}
