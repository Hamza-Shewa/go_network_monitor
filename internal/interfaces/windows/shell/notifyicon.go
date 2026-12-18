// Package shell shows an icon with a menu and pop-up messages in the Windows
// notification area.
package shell

import (
	"unicode/utf16"
)

// MenuItem is one line of the menu. A nil Click shows the line greyed out as
// information. An empty Title is a separator.
type MenuItem struct {
	Title string
	Click func()
}

// Options are the callbacks of a notification icon. They run on the icon's
// message loop, so they must return quickly. Any of them may be nil.
type Options struct {
	// Menu returns the menu to show. It is called each time the menu opens.
	Menu func() []MenuItem
	// Activate runs when the user clicks the icon. Without it a click opens the
	// menu.
	Activate func()
	// MessageClicked runs when the user clicks a pop-up message.
	MessageClicked func()
}

// copyUTF16 copies s into a fixed, zero-terminated buffer, cutting it at a
// whole character when it is too long.
func copyUTF16(dst []uint16, s string) {
	clear(dst)
	used := 0
	for _, r := range s {
		if r == 0 {
			continue
		}
		units := utf16.AppendRune(nil, r)
		if used+len(units) > len(dst)-1 {
			return
		}
		used += copy(dst[used:], units)
	}
}
