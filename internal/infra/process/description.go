package process

import (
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
)

// descriptions caches the description that programs carry in their version
// info. Each file is read once.
type descriptions struct {
	read func(path string) string

	// mu is held while reading, so a file is not read twice at the same time.
	mu    sync.Mutex
	known map[traffic.AppID]string
}

// of returns an empty string when the program has no usable description.
func (d *descriptions) of(app traffic.App) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if description, ok := d.known[app.ID]; ok {
		return description
	}
	if d.known == nil || len(d.known) >= maxDescriptions {
		d.known = make(map[traffic.AppID]string)
	}
	description := cleanDescription(d.read(app.Path))
	d.known[app.ID] = description
	return description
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
