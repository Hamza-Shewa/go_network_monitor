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
	procIsVisible  = moduser32.NewProc("IsWindowVisible")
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
	// A window that is closing is hidden first.
	if visible, _, _ := procIsVisible.Call(window); visible == 0 {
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

// showTab tells the page which tab to open, or remembers it until the page listens.
// Any program may send the message, so the position is checked.
func (h *host) showTab(index uintptr) {
	if index >= uintptr(len(tabs)) {
		return
	}
	if !h.listening {
		h.wantedTab = tabs[index]
		return
	}
	h.openTab(tabs[index])
}

func (h *host) openTab(tab string) {
	message, err := json.Marshal(map[string]string{"tab": tab})
	if err == nil {
		err = h.send(string(message))
	}
	h.logError(err)
}

// pageListens is called for every message of the page. The first one shows that
// its scripts run.
func (h *host) pageListens() {
	if h.listening {
		return
	}
	h.listening = true
	if h.wantedTab != "" {
		h.openTab(h.wantedTab)
	}
}
