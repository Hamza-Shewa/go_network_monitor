// Package etw reads the network traffic of every process from Windows event
// tracing.
package etw

import (
	"encoding/binary"
	"net/netip"
	"strings"
	"unicode/utf16"

	"usage_monitor/internal/domain/traffic"
)

// Event IDs of Microsoft-Windows-Kernel-Network. The others are connection
// events, retransmissions, and 18 and 34, which repeat received bytes when a
// program picks them up.
const (
	sentTCPv4     = 10
	receivedTCPv4 = 11
	sentTCPv6     = 26
	receivedTCPv6 = 27
	sentUDPv4     = 42
	receivedUDPv4 = 43
	sentUDPv6     = 58
	receivedUDPv6 = 59
)

// Event IDs of Microsoft-Windows-Kernel-Process.
const (
	processStarted = 1
	processExited  = 2
)

// parseFlow reads one network event. ok is false for events that are not
// traffic with another machine.
func parseFlow(id uint16, data []byte) (flow traffic.Flow, ok bool) {
	var sent bool
	var addressSize int
	switch id {
	case sentTCPv4, sentUDPv4:
		sent, addressSize = true, 4
	case receivedTCPv4, receivedUDPv4:
		sent, addressSize = false, 4
	case sentTCPv6, sentUDPv6:
		sent, addressSize = true, 16
	case receivedTCPv6, receivedUDPv6:
		sent, addressSize = false, 16
	default:
		return traffic.Flow{}, false
	}

	// Process ID, size, destination address, source address, then fields that are
	// not needed here.
	if len(data) < 8+2*addressSize {
		return traffic.Flow{}, false
	}
	size := uint64(binary.LittleEndian.Uint32(data[4:]))
	destination, _ := netip.AddrFromSlice(data[8 : 8+addressSize])
	source, _ := netip.AddrFromSlice(data[8+addressSize : 8+2*addressSize])
	if size == 0 || staysLocal(destination, source) {
		return traffic.Flow{}, false
	}

	flow.ProcessID = binary.LittleEndian.Uint32(data)
	if sent {
		flow.Sent = size
	} else {
		flow.Received = size
	}
	return flow, true
}

// staysLocal reports whether a transfer never leaves this machine. A machine
// that talks to its own network address does not use the loopback range.
func staysLocal(a, b netip.Addr) bool {
	return a.IsLoopback() || b.IsLoopback() || a == b
}

// parseProcessID reads the process ID that starts every process event.
func parseProcessID(data []byte) (processID uint32, ok bool) {
	if len(data) < 4 {
		return 0, false
	}
	return binary.LittleEndian.Uint32(data), true
}

// parseImageName reads the program path from a process start event. It returns
// an empty string when the event does not have the expected layout.
func parseImageName(version uint8, data []byte) string {
	var offset int
	switch version {
	case 0:
		// Process ID, create time, parent ID, session ID.
		offset = 4 + 8 + 4 + 4
	case 1, 2:
		// The same, then flags.
		offset = 4 + 8 + 4 + 4 + 4
	default:
		// Process ID, sequence number, create time, parent ID, parent sequence
		// number, session ID, flags, elevation type, is elevated.
		offset = 4 + 8 + 8 + 4 + 8 + 4 + 4 + 4 + 4
		// Then the integrity level as a security identifier: revision, number of
		// parts, 6 bytes, and 4 bytes per part.
		const revision, maxParts = 1, 15
		if len(data) < offset+8 || data[offset] != revision || data[offset+1] > maxParts {
			return ""
		}
		offset += 8 + 4*int(data[offset+1])
	}

	name := parseUTF16(data, offset)
	if version > 4 && !strings.HasPrefix(name, `\`) {
		// A newer Windows may have moved the fields. Do not trust odd text.
		return ""
	}
	return name
}

// parseUTF16 reads a zero-terminated string. Text without its terminator was
// cut off, so it is not returned.
func parseUTF16(data []byte, offset int) string {
	var text []uint16
	for ; offset+2 <= len(data); offset += 2 {
		unit := binary.LittleEndian.Uint16(data[offset:])
		if unit == 0 {
			return string(utf16.Decode(text))
		}
		text = append(text, unit)
	}
	return ""
}
