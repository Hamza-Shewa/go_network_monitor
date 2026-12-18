// Package process finds the application behind a process ID.
package process

import (
	"strings"
	"sync"
	"time"

	"usage_monitor/internal/domain/traffic"
)

const (
	// exitedFor is how long a finished process stays known. Trace events are
	// delivered in batches, so some arrive after the process is gone.
	exitedFor = time.Minute
	// unknownFor is how long a failed lookup is remembered. It spares a busy
	// unknown process a system call per packet but still allows a later success.
	unknownFor = 5 * time.Second
	// maxEntries is far above the number of processes on a normal machine. It
	// only matters when exit events get lost.
	maxEntries = 8192
)

// Names implements the traffic ProcessNames. It learns about processes from
// Started and Exited, and asks Windows about the ones it was not told about.
type Names struct {
	now      func() time.Time
	lookup   func(processID uint32) (path string, err error)
	devices  *deviceMap
	describe *descriptions

	mu        sync.RWMutex
	entries   map[uint32]*entry
	lastSweep time.Time
}

// entry is never changed after it is stored, only replaced. That lets App use
// one without holding the lock.
type entry struct {
	app traffic.App
	// named is false until the program's friendly name has been looked for.
	named bool
	// expires is zero for a running process.
	expires time.Time
}

func (e *entry) expired(now func() time.Time) bool {
	return !e.expires.IsZero() && !now().Before(e.expires)
}

func NewNames() *Names {
	return &Names{
		now:      time.Now,
		lookup:   processPath,
		devices:  &deviceMap{read: readDevices},
		describe: &descriptions{read: fileDescription, start: func(work func()) { go work() }},
		entries:  make(map[uint32]*entry),
	}
}

// App returns the app a process belongs to. It never waits for a file: until the
// program has been read in the background, its name is the file name.
func (n *Names) App(processID uint32) traffic.App {
	// The idle process and the Windows kernel.
	if processID == 0 || processID == 4 {
		return traffic.System()
	}

	n.mu.RLock()
	e := n.entries[processID]
	n.mu.RUnlock()

	if e == nil || e.expired(n.now) {
		e = n.find(processID, e)
	}
	if !e.named {
		e = n.name(processID, e)
	}
	return e.app
}

// Started records a new process. It replaces whatever had the same ID before,
// because Windows reuses process IDs. An empty imagePath means it is not known.
func (n *Names) Started(processID uint32, imagePath string) {
	var e *entry
	if imagePath != "" {
		e = entryFor(n.devices.drivePath(imagePath))
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	if e == nil {
		// Forget the old process, so that App asks Windows about the new one.
		delete(n.entries, processID)
		return
	}
	n.put(processID, e)
}

// Exited records the end of a process. It stays known for a short while.
func (n *Names) Exited(processID uint32) {
	n.mu.Lock()
	defer n.mu.Unlock()
	e := n.entries[processID]
	if e == nil || !e.expires.IsZero() {
		return
	}
	ended := *e
	ended.expires = n.now().Add(exitedFor)
	n.put(processID, &ended)
}

// Reset forgets every process. Call it when starts and exits may have been
// missed, because an ID may belong to another program by now.
func (n *Names) Reset() {
	n.mu.Lock()
	defer n.mu.Unlock()
	clear(n.entries)
}

// find asks Windows about a process. old is the entry App found, if any.
func (n *Names) find(processID uint32, old *entry) *entry {
	var e *entry
	if path, err := n.lookup(processID); err != nil || path == "" {
		e = &entry{app: traffic.AppFromPath(""), named: true, expires: n.now().Add(unknownFor)}
	} else {
		e = entryFor(path)
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	if current := n.entries[processID]; current != nil && current != old {
		// Started was called in the meantime, and it knows better.
		return current
	}
	n.put(processID, e)
	return e
}

// name completes an entry with the program's friendly name, once that is known.
func (n *Names) name(processID uint32, old *entry) *entry {
	description, ok := n.describe.of(old.app)
	if !ok {
		return old
	}
	e := *old
	e.named = true
	if description != "" {
		e.app.Name = description
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	if n.entries[processID] == old {
		n.put(processID, &e)
	}
	return &e
}

// put stores an entry and keeps the map from growing. The caller holds the lock.
func (n *Names) put(processID uint32, e *entry) {
	if now := n.now(); now.Sub(n.lastSweep) >= exitedFor || len(n.entries) >= maxEntries {
		n.lastSweep = now
		for id, old := range n.entries {
			if old.expired(n.now) {
				delete(n.entries, id)
			}
		}
		if len(n.entries) >= maxEntries {
			// App can find every running process again.
			clear(n.entries)
		}
	}
	n.entries[processID] = e
}

func entryFor(path string) *entry {
	if !strings.Contains(path, `\`) {
		// Parts of Windows that run as a process without a program file, such as
		// "Registry" and "MemCompression".
		return &entry{app: traffic.System(), named: true}
	}
	return &entry{app: traffic.AppFromPath(path), named: !onDrive(path)}
}

// onDrive reports whether a path starts with a drive letter. Other paths are
// network shares, which can take seconds to answer, or unmapped devices.
func onDrive(path string) bool {
	return len(path) > 2 && path[1] == ':' && path[2] == '\\'
}
