package window

import (
	"fmt"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// go-webview2 keeps these COM methods to itself, and it reads GetLastError
// instead of the result each method returns. These few calls do without it.
// Each number is the position of a method in WebView2.h, counted from
// QueryInterface.
const (
	methodQueryInterface = 0
	methodRelease        = 2

	controllerClose           = 24
	controllerGetCoreWebView2 = 25

	webviewGetSettings           = 3
	webviewAddNavigationStarting = 7
	webviewAddProcessFailed      = 25
	webviewPostWebMessageAsJSON  = 32
	webviewAddNewWindowRequested = 44

	settingsPutScriptDialogs = 8
	settingsPutStatusBar     = 10
	settingsPutDevTools      = 12
	settingsPutContextMenus  = 14
	settingsPutHostObjects   = 16
	settingsPutErrorPage     = 20
	settings3PutBrowserKeys  = 24
	settings6PutSwipe        = 32

	navigationPutCancel      = 8
	newWindowPutHandled      = 6
	processFailedGetKind     = 3
	processFailedBrowserGone = 0
	processFailedPageGone    = 1
)

var (
	iidUnknown   = windows.GUID{Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidSettings3 = windows.GUID{Data1: 0xfdb5ab74, Data2: 0xaf33, Data3: 0x4854, Data4: [8]byte{0x84, 0xf0, 0x0a, 0x63, 0x1d, 0xeb, 0x5e, 0xba}}
	iidSettings6 = windows.GUID{Data1: 0x11cb3acd, Data2: 0x9bc8, Data3: 0x43b8, Data4: [8]byte{0x83, 0xbf, 0xf4, 0x07, 0x53, 0x71, 0x4f, 0x87}}
)

// comObject points at a COM object, which starts with a pointer to its methods.
type comObject = unsafe.Pointer

// comCall calls one method and turns a failed result into an error.
//
//go:uintptrescapes
func comCall(object comObject, method uintptr, args ...uintptr) error {
	methods := *(*unsafe.Pointer)(object)
	address := *(*uintptr)(unsafe.Add(methods, method*unsafe.Sizeof(uintptr(0))))
	result, _, _ := syscall.SyscallN(address, append([]uintptr{uintptr(object)}, args...)...)
	if int32(result) < 0 {
		return fmt.Errorf("WebView2 call %d failed: %w (0x%08x)", method, syscall.Errno(uint32(result)), uint32(result))
	}
	return nil
}

// comHandler is a COM object that WebView2 calls when an event happens.
type comHandler struct {
	methods *[4]uintptr
	invoke  func(args comObject)
}

// comHandlerMethods are shared, because a Windows callback is never freed.
var comHandlerMethods = sync.OnceValue(func() *[4]uintptr {
	return &[4]uintptr{
		windows.NewCallback(func(this *comHandler, iid *windows.GUID, object *unsafe.Pointer) uintptr {
			if *iid != iidUnknown {
				*object = nil
				return uintptr(windows.E_NOINTERFACE)
			}
			*object = unsafe.Pointer(this)
			return 0
		}),
		// The window owns its handlers, so counting references is not needed.
		windows.NewCallback(func(this *comHandler) uintptr { return 1 }),
		windows.NewCallback(func(this *comHandler) uintptr { return 1 }),
		windows.NewCallback(func(this *comHandler, sender, args comObject) uintptr {
			this.invoke(args)
			return 0
		}),
	}
})

func newComHandler(invoke func(args comObject)) *comHandler {
	return &comHandler{methods: comHandlerMethods(), invoke: invoke}
}
