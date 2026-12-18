package process

import (
	"strings"
	"sync"
)

// deviceMap turns kernel paths such as \Device\HarddiskVolume3\app.exe into
// drive paths such as C:\app.exe.
type deviceMap struct {
	// read returns the device behind each drive, such as "C:" to
	// \Device\HarddiskVolume3.
	read func() map[string]string

	mu     sync.Mutex
	drives map[string]string // lower-case device to drive
}

// drivePath returns path unchanged when no drive letter belongs to it.
func (m *deviceMap) drivePath(path string) string {
	device, rest, ok := splitDevice(path)
	if !ok {
		return path
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	drive, ok := m.drives[device]
	if !ok {
		// A drive may have been plugged in since the last read.
		m.drives = drivesByDevice(m.read())
		drive, ok = m.drives[device]
	}
	if !ok {
		return path
	}
	return drive + rest
}

// splitDevice splits \Device\HarddiskVolume3\dir\app.exe into the lower-case
// device and \dir\app.exe.
func splitDevice(path string) (device, rest string, ok bool) {
	const prefix = `\device\`
	if len(path) < len(prefix) || !strings.EqualFold(path[:len(prefix)], prefix) {
		return "", "", false
	}
	end := strings.IndexByte(path[len(prefix):], '\\')
	if end <= 0 {
		return "", "", false
	}
	end += len(prefix)
	return strings.ToLower(path[:end]), path[end:], true
}

func drivesByDevice(devices map[string]string) map[string]string {
	drives := make(map[string]string, len(devices))
	for drive, device := range devices {
		device = strings.ToLower(device)
		// Two letters can share a device. Always pick the same one.
		if other, ok := drives[device]; !ok || drive < other {
			drives[device] = drive
		}
	}
	return drives
}
