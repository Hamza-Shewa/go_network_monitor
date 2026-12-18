package process

import (
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"usage_monitor/internal/domain/traffic"
)

const (
	maxDescription = 100
	// maxDescriptions limits memory on machines that run many programs from
	// temporary folders.
	maxDescriptions = 4096
	// maxWaiting limits how many programs wait to be read.
	maxWaiting = 1024
)

// descriptions finds the description that programs carry in their version info.
//
// Files are read in the background, one at a time and each once. A slow disk, or
// a program that keeps the file locked, can make reading take forever, and the
// trace must not wait for that.
type descriptions struct {
	read func(path string) string
	// start runs work in the background.
	start func(work func())

	mu      sync.Mutex
	known   map[traffic.AppID]string
	waiting []traffic.App // the first one is being read
}

// of returns the description, which is empty when the program has no usable one.
// ok is false while it is not known yet.
func (d *descriptions) of(app traffic.App) (description string, ok bool) {
	description, ok, first := d.ask(app)
	if !first {
		return description, ok
	}
	d.start(d.work)
	d.mu.Lock()
	defer d.mu.Unlock()
	description, ok = d.known[app.ID]
	return description, ok
}

// ask puts an unknown app in the queue. first means that nothing reads the queue
// yet.
func (d *descriptions) ask(app traffic.App) (description string, ok, first bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if description, ok := d.known[app.ID]; ok {
		return description, true, false
	}
	same := func(other traffic.App) bool { return other.ID == app.ID }
	if len(d.waiting) >= maxWaiting || slices.ContainsFunc(d.waiting, same) {
		return "", false, false
	}
	d.waiting = append(d.waiting, app)
	return "", false, len(d.waiting) == 1
}

// work reads until nothing is waiting.
func (d *descriptions) work() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for len(d.waiting) > 0 {
		app := d.waiting[0]
		d.mu.Unlock()
		description := cleanDescription(d.read(app.Path))
		d.mu.Lock()
		if d.known == nil || len(d.known) >= maxDescriptions {
			d.known = make(map[traffic.AppID]string)
		}
		d.known[app.ID] = description
		d.waiting = slices.Delete(d.waiting, 0, 1)
	}
}

// cleanDescription returns an empty string for text that does not work as a
// name. Any program can put anything there.
func cleanDescription(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > maxDescription {
		return ""
	}
	for _, r := range s {
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			return ""
		}
	}
	return s
}
