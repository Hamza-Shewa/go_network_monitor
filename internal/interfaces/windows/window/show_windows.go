package window

import (
	"encoding/json"
	"slices"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procFindWindow = moduser32.NewProc("FindWindowW")
	procIsIconic   = moduser32.NewProc("IsIconic")
)

const (
	wmShowTab = 0x8002 // WM_APP+2: wParam is the position of a tab in tabs
	swRestore = 9
)

// Show brings the open window with this title to the front, also when it belongs
// to another process, and switches it to a tab. It reports whether there is one.
func Show(title, tab string) bool {
	text, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return false
	}
	window, _, _ := procFindWindow.Call(uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(className))), uintptr(unsafe.Pointer(text)))
	if window == 0 {
		return false
	}
	if minimized, _, _ := procIsIconic.Call(window); minimized != 0 {
		procShowWindow.Call(window, swRestore)
	}
	procSetForegroundWindow.Call(window)
	if index := slices.Index(tabs, tab); index >= 0 {
		procPostMessage.Call(window, wmShowTab, uintptr(index), 0)
	}
	return true
}

// showTab tells the page which tab to open. Any program may send the message, so
// the position is checked.
func (h *host) showTab(index uintptr) {
	if h.webview == nil || index >= uintptr(len(tabs)) {
		return
	}
	message, err := json.Marshal(map[string]string{"tab": tabs[index]})
	if err != nil {
		return
	}
	h.logError(h.send(string(message)))
}
