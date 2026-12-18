package window

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"github.com/jchv/go-webview2/pkg/edge"
	"github.com/jchv/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	moduser32 = windows.NewLazySystemDLL("user32.dll")
	modgdi32  = windows.NewLazySystemDLL("gdi32.dll")
	moddwmapi = windows.NewLazySystemDLL("dwmapi.dll")

	procRegisterClassEx          = moduser32.NewProc("RegisterClassExW")
	procCreateWindowEx           = moduser32.NewProc("CreateWindowExW")
	procDestroyWindow            = moduser32.NewProc("DestroyWindow")
	procDefWindowProc            = moduser32.NewProc("DefWindowProcW")
	procShowWindow               = moduser32.NewProc("ShowWindow")
	procSetForegroundWindow      = moduser32.NewProc("SetForegroundWindow")
	procSetWindowPos             = moduser32.NewProc("SetWindowPos")
	procGetClientRect            = moduser32.NewProc("GetClientRect")
	procFillRect                 = moduser32.NewProc("FillRect")
	procInvalidateRect           = moduser32.NewProc("InvalidateRect")
	procGetMessage               = moduser32.NewProc("GetMessageW")
	procTranslateMessage         = moduser32.NewProc("TranslateMessage")
	procDispatchMessage          = moduser32.NewProc("DispatchMessageW")
	procPostMessage              = moduser32.NewProc("PostMessageW")
	procSendMessage              = moduser32.NewProc("SendMessageW")
	procPostQuitMessage          = moduser32.NewProc("PostQuitMessage")
	procLoadCursor               = moduser32.NewProc("LoadCursorW")
	procCreateIconFromResourceEx = moduser32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon              = moduser32.NewProc("DestroyIcon")
	procSystemParametersInfo     = moduser32.NewProc("SystemParametersInfoW")
	procGetSystemMetricsForDpi   = moduser32.NewProc("GetSystemMetricsForDpi")
	procGetDpiForWindow          = moduser32.NewProc("GetDpiForWindow")
	procGetDpiForSystem          = moduser32.NewProc("GetDpiForSystem")
	procAdjustWindowRectExForDpi = moduser32.NewProc("AdjustWindowRectExForDpi")
	procSetThreadDpiAwarenessCtx = moduser32.NewProc("SetThreadDpiAwarenessContext")
	procCreateSolidBrush         = modgdi32.NewProc("CreateSolidBrush")
	procDeleteObject             = modgdi32.NewProc("DeleteObject")
	procDwmSetWindowAttribute    = moddwmapi.NewProc("DwmSetWindowAttribute")
	dpiAwarenessPerMonitorV2     = ^uintptr(3) // -4
	errWindowClosed              = errors.New("the window was closed")
	errPageStopped               = errors.New("the page stopped working")
	registerClass                = sync.OnceValue(registerWindowClass)
	hosts                        sync.Map // thread ID -> *host
)

const (
	className = "usage_monitor_window"

	// Sizes of the page itself, at 100% scaling.
	startWidth, startHeight = 1080, 720
	minWidth, minHeight     = 720, 480

	// Settings that make the page safer need a runtime from 2021 or later.
	minRuntimeMajor = 94

	wmMove          = 0x0003
	wmDestroy       = 0x0002
	wmSize          = 0x0005
	wmSetFocus      = 0x0007
	wmClose         = 0x0010
	wmEraseBkgnd    = 0x0014
	wmSettingChange = 0x001A
	wmGetMinMaxInfo = 0x0024
	wmSetIcon       = 0x0080
	wmMoving        = 0x0216
	wmDpiChanged    = 0x02E0
	wmRunTasks      = 0x8001 // WM_APP+1: run queued tasks

	sizeMinimized = 1

	wsOverlappedWindow = 0x00CF0000
	swHide             = 0
	swShowNormal       = 1
	swpNoZOrder        = 0x0004
	swpNoActivate      = 0x0010
	smCxIcon           = 11
	smCxSmallIcon      = 49
	idcArrow           = 32512
	spiGetWorkArea     = 0x0030

	dwmUseImmersiveDarkMode = 20
	dwmCaptionColor         = 35

	iconResourceVersion = 0x00030000
)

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

type rect struct{ left, top, right, bottom int32 }

type message struct {
	window  windows.HWND
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
	private uint32
}

// minMaxInfo is MINMAXINFO.
type minMaxInfo struct {
	reserved, maxSize, maxPosition, minTrackSize, maxTrackSize point
}

// host is one open window. Everything but the fields under mu belongs to the
// window's thread.
type host struct {
	options Options
	bridge  *Bridge
	ctx     context.Context
	handle  windows.HWND
	browser *edge.Chromium
	webview comObject // nil until the browser is ready
	// handlers are only referenced by WebView2, which Go's collector cannot see.
	handlers  []*comHandler
	navigated bool
	hidden    bool
	listening bool   // the page asked for something, so it runs
	wantedTab string // to open once it does
	icons     []windows.Handle
	brush     uintptr
	err       error

	mu     sync.Mutex
	tasks  []func()
	closed bool
}

// Run shows the window and returns when the user closes it or ctx is
// cancelled. It may be called from any goroutine, and again once it returned.
func Run(ctx context.Context, options Options) error {
	if options.API == nil {
		return errors.New("the window needs an API")
	}
	if options.DataDir == "" {
		return errors.New("the window needs a data folder")
	}
	page, err := Page(options.StartTab)
	if err != nil {
		return err
	}
	if err := checkRuntime(); err != nil {
		return err
	}
	if err := os.MkdirAll(options.DataDir, 0o700); err != nil {
		return fmt.Errorf("create data folder: %w", err)
	}

	done := make(chan error, 1)
	go func() {
		// The window and the browser belong to this thread. Never unlocking it
		// makes Go end the thread with the goroutine, and Windows then cleans up
		// whatever was still tied to it.
		runtime.LockOSThread()
		done <- runWindow(ctx, options, page)
	}()
	return <-done
}

// checkRuntime finds a missing runtime up front, because go-webview2 only logs
// it, or ends the whole program.
func checkRuntime() error {
	version, err := webviewloader.GetInstalledVersion()
	if err != nil {
		return fmt.Errorf("look for the WebView2 Runtime: %w", err)
	}
	if version == "" {
		return ErrRuntimeMissing
	}
	major, _, _ := strings.Cut(version, ".")
	if number, err := strconv.Atoi(major); err != nil || number < minRuntimeMajor {
		return fmt.Errorf("WebView2 Runtime %s is too old; version %d or later is needed", version, minRuntimeMajor)
	}
	return nil
}

func runWindow(ctx context.Context, options Options, page string) (err error) {
	// The page must be sharp at any scaling, whatever the rest of the program does.
	procSetThreadDpiAwarenessCtx.Call(dpiAwarenessPerMonitorV2)
	// S_FALSE means this thread already was set up the same way.
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && !errors.Is(err, windows.Errno(windows.S_FALSE)) {
		return fmt.Errorf("start COM: %w", err)
	}
	defer windows.CoUninitialize()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	h := &host{options: options, bridge: NewBridge(options.API, options.System, options.SystemInterval), ctx: ctx}
	thread := windows.GetCurrentThreadId()
	hosts.Store(thread, h)
	defer hosts.Delete(thread)
	defer h.cleanUp()

	if err := h.createWindow(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { h.post(wmClose) })
	defer stop()

	if err := h.startBrowser(page); err != nil {
		if errors.Is(err, errWindowClosed) {
			return nil
		}
		return err
	}
	return h.loop()
}

func (h *host) loop() error {
	var m message
	for {
		result, _, err := procGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		switch int32(result) {
		case 0:
			return h.err
		case -1:
			return fmt.Errorf("read window message: %w", err)
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// registerWindowClass runs once: a Windows callback is never freed, so each
// window must not create its own.
func registerWindowClass() error {
	var instance windows.Handle
	if err := windows.GetModuleHandleEx(0, nil, &instance); err != nil {
		return fmt.Errorf("get module handle: %w", err)
	}
	cursor, _, _ := procLoadCursor.Call(0, idcArrow)
	class := windowClass{
		wndProc: windows.NewCallback(func(window windows.HWND, msg uint32, wParam, lParam uintptr) uintptr {
			// A thread has one window, and this is found even for the messages that
			// arrive before CreateWindowEx has returned.
			if h, ok := hosts.Load(windows.GetCurrentThreadId()); ok {
				return h.(*host).windowProc(window, msg, wParam, lParam)
			}
			result, _, _ := procDefWindowProc.Call(uintptr(window), uintptr(msg), wParam, lParam)
			return result
		}),
		instance:  instance,
		cursor:    windows.Handle(cursor),
		className: windows.StringToUTF16Ptr(className),
	}
	class.size = uint32(unsafe.Sizeof(class))
	if atom, _, err := procRegisterClassEx.Call(uintptr(unsafe.Pointer(&class))); atom == 0 {
		return fmt.Errorf("register window class: %w", err)
	}
	return nil
}

func (h *host) createWindow() error {
	if err := registerClass(); err != nil {
		return err
	}
	dpi, _, _ := procGetDpiForSystem.Call()
	width, height := frameSize(startWidth, startHeight, dpi)
	var area rect
	procSystemParametersInfo.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&area)), 0)
	width, height = min(width, area.right-area.left), min(height, area.bottom-area.top)
	left, top := (area.left+area.right-width)/2, (area.top+area.bottom-height)/2

	title, err := windows.UTF16PtrFromString(cmp.Or(h.options.Title, DefaultTitle))
	if err != nil {
		return fmt.Errorf("window title: %w", err)
	}
	window, _, err := procCreateWindowEx.Call(0,
		uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(className))),
		uintptr(unsafe.Pointer(title)),
		wsOverlappedWindow, uintptr(left), uintptr(top), uintptr(width), uintptr(height), 0, 0, 0, 0)
	if window == 0 {
		return fmt.Errorf("create window: %w", err)
	}
	h.mu.Lock()
	h.handle = windows.HWND(window)
	h.mu.Unlock()

	h.setIcons()
	h.applyTheme()
	procShowWindow.Call(window, swShowNormal)
	procSetForegroundWindow.Call(window)
	return nil
}

// startBrowser puts the browser in the window. Until it returns, messages are
// handled by go-webview2's own loop.
func (h *host) startBrowser(page string) (err error) {
	// go-webview2 crashes when the browser does not start, or when the window is
	// closed before it did. Only this window may end then, not the program.
	defer func() {
		if cause := recover(); cause != nil {
			err = fmt.Errorf("start WebView2: %v", cause)
		}
		if h.isClosed() {
			err = errWindowClosed
		}
	}()

	browser := edge.NewChromium()
	browser.DataPath = h.options.DataDir
	browser.SetGlobalPermission(edge.CoreWebView2PermissionStateDeny)
	browser.MessageCallback = h.onMessage
	h.browser = browser
	if !browser.Embed(uintptr(h.handle)) {
		return errors.New("start WebView2: see the log for the reason")
	}
	var webview comObject
	if err := comCall(h.controller(), controllerGetCoreWebView2, uintptr(unsafe.Pointer(&webview))); err != nil {
		return err
	}
	if err := h.lockDown(webview); err != nil {
		return err
	}
	h.webview = webview
	h.applyTheme()
	browser.Resize()
	browser.NavigateToString(page)
	browser.Focus()
	return nil
}

func (h *host) controller() comObject {
	return comObject(h.browser.GetController())
}

// lockDown keeps the browser on our page and turns off what a window does not
// need.
func (h *host) lockDown(webview comObject) error {
	var settings comObject
	if err := comCall(webview, webviewGetSettings, uintptr(unsafe.Pointer(&settings))); err != nil {
		return err
	}
	defer comCall(settings, methodRelease)
	var debug uintptr
	if h.options.Debug {
		debug = 1
	}
	for _, setting := range []struct{ method, value uintptr }{
		{settingsPutDevTools, debug},
		{settingsPutContextMenus, debug},
		{settingsPutScriptDialogs, 0},
		{settingsPutStatusBar, 0},
		{settingsPutHostObjects, 0},
		{settingsPutErrorPage, 0},
	} {
		if err := comCall(settings, setting.method, setting.value); err != nil {
			return err
		}
	}
	// Reload, print, find, and back by key or swipe make no sense here.
	if err := putNewerSetting(settings, &iidSettings3, settings3PutBrowserKeys, debug); err != nil {
		return err
	}
	if err := putNewerSetting(settings, &iidSettings6, settings6PutSwipe, 0); err != nil {
		return err
	}

	listen := func(method uintptr, invoke func(args comObject)) error {
		handler := newComHandler(invoke)
		h.handlers = append(h.handlers, handler)
		var token int64
		return comCall(webview, method, uintptr(unsafe.Pointer(handler)), uintptr(unsafe.Pointer(&token)))
	}
	// Whatever is loaded here may read the user's traffic, so only our page may be.
	if err := listen(webviewAddNavigationStarting, func(args comObject) {
		if h.navigated {
			h.logError(comCall(args, navigationPutCancel, 1))
		}
		h.navigated = true
	}); err != nil {
		return err
	}
	if err := listen(webviewAddNewWindowRequested, func(args comObject) {
		h.logError(comCall(args, newWindowPutHandled, 1))
	}); err != nil {
		return err
	}
	return listen(webviewAddProcessFailed, func(args comObject) {
		var kind uint32
		if err := comCall(args, processFailedGetKind, uintptr(unsafe.Pointer(&kind))); err != nil {
			h.logError(err)
			return
		}
		// Other helper processes are restarted by the browser itself.
		if kind == processFailedBrowserGone || kind == processFailedPageGone {
			h.err = errPageStopped
			h.post(wmClose)
		}
	})
}

func putNewerSetting(settings comObject, iid *windows.GUID, method, value uintptr) error {
	var newer comObject
	if err := comCall(settings, methodQueryInterface, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&newer))); err != nil {
		return err
	}
	defer comCall(newer, methodRelease)
	return comCall(newer, method, value)
}

func (h *host) logError(err error) {
	if err != nil {
		log.Printf("window: %v", err)
	}
}

// onMessage runs on the window's thread. The service may be slow, so each call
// gets its own goroutine and only the answer comes back here.
func (h *host) onMessage(text string) {
	h.pageListens()
	go func() {
		answer, ok := h.bridge.Handle(h.ctx, text)
		if !ok {
			return
		}
		h.enqueue(func() { h.logError(h.send(answer)) })
	}()
}

// send gives the page a JSON text. Only the window's thread may call it.
func (h *host) send(text string) error {
	if h.webview == nil {
		return nil
	}
	encoded, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return err
	}
	return comCall(h.webview, webviewPostWebMessageAsJSON, uintptr(unsafe.Pointer(encoded)))
}

func (h *host) windowProc(window windows.HWND, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmRunTasks:
		h.runTasks()
		return 0
	case wmShowTab:
		h.showTab(wParam)
		return 0
	case wmSize:
		h.resize(wParam == sizeMinimized)
		return 0
	case wmMove, wmMoving:
		if h.webview != nil {
			h.browser.NotifyParentWindowPositionChanged()
		}
	case wmSetFocus:
		if h.webview != nil {
			h.browser.Focus()
		}
		return 0
	case wmGetMinMaxInfo:
		dpi, _, _ := procGetDpiForWindow.Call(uintptr(window))
		width, height := frameSize(minWidth, minHeight, dpi)
		// lParam points at memory owned by Windows.
		info := *(**minMaxInfo)(unsafe.Pointer(&lParam))
		info.minTrackSize = point{width, height}
		return 0
	case wmDpiChanged:
		r := **(**rect)(unsafe.Pointer(&lParam))
		procSetWindowPos.Call(uintptr(window), 0, uintptr(r.left), uintptr(r.top), uintptr(r.right-r.left), uintptr(r.bottom-r.top), swpNoZOrder|swpNoActivate)
		return 0
	case wmSettingChange:
		h.applyTheme()
	case wmEraseBkgnd:
		// Shown until the page is ready, so it has the page's colour.
		var r rect
		procGetClientRect.Call(uintptr(window), uintptr(unsafe.Pointer(&r)))
		procFillRect.Call(wParam, uintptr(unsafe.Pointer(&r)), h.brush)
		return 1
	case wmClose:
		// Closing the browser takes a moment; the window should go at once.
		procShowWindow.Call(uintptr(window), swHide)
		procDestroyWindow.Call(uintptr(window))
		return 0
	case wmDestroy:
		h.closeBrowser()
		procPostQuitMessage.Call(0)
		return 0
	}
	result, _, _ := procDefWindowProc.Call(uintptr(window), uintptr(msg), wParam, lParam)
	return result
}

// resize also tells the page when it cannot be seen, so that it stops polling.
func (h *host) resize(minimized bool) {
	if h.webview == nil {
		return
	}
	if minimized {
		h.hidden = true
		h.browser.Hide()
		return
	}
	h.browser.Resize()
	if h.hidden {
		h.hidden = false
		h.browser.Show()
	}
}

func (h *host) closeBrowser() {
	h.mu.Lock()
	h.closed = true
	h.tasks = nil
	h.mu.Unlock()
	if h.webview != nil {
		h.logError(comCall(h.controller(), controllerClose))
		h.webview = nil
	}
}

func (h *host) cleanUp() {
	if !h.isClosed() && h.handle != 0 {
		procDestroyWindow.Call(uintptr(h.handle))
	}
	for _, icon := range h.icons {
		procDestroyIcon.Call(uintptr(icon))
	}
	procDeleteObject.Call(h.brush)
}

type frameColor struct{ red, green, blue uint8 }

// These are --page in style.css.
var (
	lightFrame = frameColor{0xf5, 0xf6, 0xf8}
	darkFrame  = frameColor{0x11, 0x12, 0x13}
)

// applyTheme gives the frame the colours the page picks for itself.
func (h *host) applyTheme() {
	var dark uint32 = 1
	frame := darkFrame
	if lightApps() {
		dark, frame = 0, lightFrame
	}
	color := uint32(frame.red) | uint32(frame.green)<<8 | uint32(frame.blue)<<16

	brush, _, _ := procCreateSolidBrush.Call(uintptr(color))
	procDeleteObject.Call(h.brush)
	h.brush = brush
	// Older Windows versions refuse these, and then keep their normal frame.
	procDwmSetWindowAttribute.Call(uintptr(h.handle), dwmUseImmersiveDarkMode, uintptr(unsafe.Pointer(&dark)), unsafe.Sizeof(dark))
	procDwmSetWindowAttribute.Call(uintptr(h.handle), dwmCaptionColor, uintptr(unsafe.Pointer(&color)), unsafe.Sizeof(color))
	procInvalidateRect.Call(uintptr(h.handle), 0, 1)
	if h.webview != nil {
		if controller := h.browser.GetController().GetICoreWebView2Controller2(); controller != nil {
			controller.PutDefaultBackgroundColor(edge.COREWEBVIEW2_COLOR{A: 255, R: frame.red, G: frame.green, B: frame.blue})
			comCall(comObject(controller), methodRelease)
		}
	}
}

// lightApps reports whether the user chose the light theme for apps.
func lightApps() bool {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return true
	}
	defer key.Close()
	value, _, err := key.GetIntegerValue("AppsUseLightTheme")
	return err != nil || value != 0
}

func (h *host) setIcons() {
	dpi, _, _ := procGetDpiForWindow.Call(uintptr(h.handle))
	for which, metric := range []uintptr{smCxSmallIcon, smCxIcon} { // ICON_SMALL, ICON_BIG
		size, _, _ := procGetSystemMetricsForDpi.Call(metric, dpi)
		png, err := drawIcon(int(size))
		if err != nil {
			h.logError(err)
			continue
		}
		icon, _, _ := procCreateIconFromResourceEx.Call(uintptr(unsafe.Pointer(&png[0])), uintptr(len(png)), 1, iconResourceVersion, 0, 0, 0)
		if icon == 0 {
			continue
		}
		h.icons = append(h.icons, windows.Handle(icon))
		procSendMessage.Call(uintptr(h.handle), wmSetIcon, uintptr(which), icon)
	}
}

// frameSize returns the outer size of a window whose page has the given size at
// 100% scaling.
func frameSize(width, height int32, dpi uintptr) (int32, int32) {
	r := rect{right: width * int32(dpi) / 96, bottom: height * int32(dpi) / 96}
	procAdjustWindowRectExForDpi.Call(uintptr(unsafe.Pointer(&r)), wsOverlappedWindow, 0, 0, dpi)
	return r.right - r.left, r.bottom - r.top
}

// enqueue hands work to the window's thread. It is dropped after the window has
// closed.
func (h *host) enqueue(task func()) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.tasks = append(h.tasks, task)
	h.mu.Unlock()
	h.post(wmRunTasks)
}

func (h *host) runTasks() {
	h.mu.Lock()
	tasks := h.tasks
	h.tasks = nil
	h.mu.Unlock()
	for _, task := range tasks {
		task()
	}
}

func (h *host) post(msg uint32) {
	h.mu.Lock()
	window, closed := h.handle, h.closed
	h.mu.Unlock()
	if window != 0 && !closed {
		procPostMessage.Call(uintptr(window), uintptr(msg), 0, 0)
	}
}

func (h *host) isClosed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closed
}
