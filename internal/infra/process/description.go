package process

import (
	"slices"
	"strings"
	"sync"
	"time"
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
	// readTimeout is how long others wait for a file that cannot be read.
	readTimeout = 30 * time.Second
	// maxStuck limits how many such files are left behind, still being read.
	maxStuck = 8
)

// descriptions finds the description that programs carry in their version info.
//
// Files are read in the background, one at a time and each once. A slow disk, or
// a program that keeps the file locked, can make reading take forever. Neither
// the trace nor the other files wait for that.
type descriptions struct {
	read func(path string) string
	// start runs work in the background.
	start func(work func())

	mu      sync.Mutex
	known   map[traffic.AppID]string
	waiting []traffic.App // the first one is being read
	began   time.Time     // when reading the first one began
	reader  int           // counts up when a new reader replaces a stuck one
	stuck   int           // replaced readers that did not return yet
}

// of returns the description, which is empty when the program has no usable one.
// ok is false while it is not known yet.
func (d *descriptions) of(app traffic.App) (description string, ok bool) {
	description, ok, start := d.ask(app)
	if !start {
		return description, ok
	}
	d.start(d.work)
	d.mu.Lock()
	defer d.mu.Unlock()
	description, ok = d.known[app.ID]
	return description, ok
}

// ask puts an unknown app in the queue. start means that the queue needs a
// reader.
func (d *descriptions) ask(app traffic.App) (description string, ok, start bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.waiting) > 0 && d.stuck < maxStuck && time.Since(d.began) > readTimeout {
		d.remember(d.waiting[0].ID, "") // the file name has to do
		d.waiting = slices.Delete(d.waiting, 0, 1)
		d.began = time.Now()
		d.reader++
		d.stuck++
		start = len(d.waiting) > 0
	}
	if description, ok := d.known[app.ID]; ok {
		return description, true, start
	}
	same := func(other traffic.App) bool { return other.ID == app.ID }
	if len(d.waiting) >= maxWaiting || slices.ContainsFunc(d.waiting, same) {
		return "", false, start
	}
	d.waiting = append(d.waiting, app)
	if len(d.waiting) == 1 {
		d.began = time.Now()
		start = true
	}
	return "", false, start
}

// work reads until nothing is waiting, or until another reader took over.
func (d *descriptions) work() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for reader := d.reader; len(d.waiting) > 0; {
		app := d.waiting[0]
		d.began = time.Now()
		d.mu.Unlock()
		description := cleanDescription(d.read(app.Path))
		d.mu.Lock()
		d.remember(app.ID, description)
		if d.reader != reader {
			d.stuck--
			return
		}
		d.waiting = slices.Delete(d.waiting, 0, 1)
	}
}

func (d *descriptions) remember(app traffic.AppID, description string) {
	if d.known == nil || len(d.known) >= maxDescriptions {
		d.known = make(map[traffic.AppID]string)
	}
	d.known[app] = description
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
