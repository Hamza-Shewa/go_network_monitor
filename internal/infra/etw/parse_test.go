package etw

import (
	"encoding/binary"
	"net/netip"
	"slices"
	"testing"
	"unicode/utf16"

	"usage_monitor/internal/domain/traffic"
)

// networkEvent builds the payload of a transfer event, with the fields that
// follow the addresses.
func networkEvent(processID, size uint32, destination, source string) []byte {
	data := binary.LittleEndian.AppendUint32(nil, processID)
	data = binary.LittleEndian.AppendUint32(data, size)
	data = append(data, netip.MustParseAddr(destination).AsSlice()...)
	data = append(data, netip.MustParseAddr(source).AsSlice()...)
	data = append(data, 0x01, 0xbb, 0xc0, 0x00)
	return append(data, make([]byte, 8)...)
}

func text(s string) []byte {
	var data []byte
	for _, unit := range utf16.Encode([]rune(s + "\x00")) {
		data = binary.LittleEndian.AppendUint16(data, unit)
	}
	return data
}

// startEvent builds a process start payload. Filler bytes are not zero, so that
// a wrong offset shows.
func startEvent(version uint8, processID uint32, sidParts int, image string) []byte {
	filler := func(n int) []byte { return slices.Repeat([]byte{0xEE}, n) }
	data := binary.LittleEndian.AppendUint32(nil, processID)
	switch version {
	case 0:
		data = append(data, filler(16)...)
	case 1, 2:
		data = append(data, filler(20)...)
	default:
		data = append(data, filler(44)...)
		data = append(data, 1, byte(sidParts))
		data = append(data, filler(6+4*sidParts)...)
	}
	data = append(data, text(image)...)
	if version >= 2 {
		// Checksum, time stamp, package name, app ID.
		data = append(data, filler(8)...)
		data = append(data, text("Package_1.0")...)
		data = append(data, text("App")...)
	}
	return data
}

func TestParseFlow(t *testing.T) {
	v4 := networkEvent(1234, 1500, "93.184.216.34", "192.168.1.10")
	v6 := networkEvent(1234, 1500, "2606:2800::1", "2001:db8::10")
	sent := traffic.Flow{ProcessID: 1234, Bytes: traffic.Bytes{Sent: 1500}}
	received := traffic.Flow{ProcessID: 1234, Bytes: traffic.Bytes{Received: 1500}}

	tests := []struct {
		name string
		id   uint16
		data []byte
		want traffic.Flow
		ok   bool
	}{
		{"tcp4 sent", 10, v4, sent, true},
		{"tcp4 received", 11, v4, received, true},
		{"tcp6 sent", 26, v6, sent, true},
		{"tcp6 received", 27, v6, received, true},
		{"udp4 sent", 42, v4, sent, true},
		{"udp4 received", 43, v4, received, true},
		{"udp6 sent", 58, v6, sent, true},
		{"udp6 received", 59, v6, received, true},
		{"size above 2 GB", 10, networkEvent(1, 0xFFFFFFFF, "1.1.1.1", "10.0.0.2"), traffic.Flow{ProcessID: 1, Bytes: traffic.Bytes{Sent: 0xFFFFFFFF}}, true},

		{"connection event", 12, v4, traffic.Flow{}, false},
		{"retransmission", 14, v4, traffic.Flow{}, false},
		{"tcp4 copy to program", 18, v4, traffic.Flow{}, false},
		{"tcp6 copy to program", 34, v6, traffic.Flow{}, false},
		{"unknown event", 999, v4, traffic.Flow{}, false},
		{"nothing transferred", 10, networkEvent(1, 0, "1.1.1.1", "10.0.0.2"), traffic.Flow{}, false},

		{"loopback", 10, networkEvent(1, 9, "127.0.0.1", "127.0.0.1"), traffic.Flow{}, false},
		{"loopback range", 11, networkEvent(1, 9, "127.8.9.1", "127.0.0.1"), traffic.Flow{}, false},
		{"loopback source only", 42, networkEvent(1, 9, "10.0.0.2", "127.0.0.1"), traffic.Flow{}, false},
		{"loopback destination only", 42, networkEvent(1, 9, "127.0.0.1", "10.0.0.2"), traffic.Flow{}, false},
		{"loopback v6", 26, networkEvent(1, 9, "::1", "::1"), traffic.Flow{}, false},
		{"loopback mapped into v6", 27, networkEvent(1, 9, "::ffff:127.0.0.1", "::ffff:127.0.0.2"), traffic.Flow{}, false},
		{"own address", 10, networkEvent(1, 9, "192.168.1.10", "192.168.1.10"), traffic.Flow{}, false},
		{"own address v6", 58, networkEvent(1, 9, "2001:db8::10", "2001:db8::10"), traffic.Flow{}, false},
		{"mapped address of another machine", 26, networkEvent(1, 9, "::ffff:8.8.8.8", "::ffff:10.0.0.2"), traffic.Flow{ProcessID: 1, Bytes: traffic.Bytes{Sent: 9}}, true},

		{"empty", 10, nil, traffic.Flow{}, false},
		{"cut v4", 10, v4[:15], traffic.Flow{}, false},
		{"shortest v4", 10, v4[:16], sent, true},
		{"cut v6", 26, v6[:39], traffic.Flow{}, false},
		{"shortest v6", 26, v6[:40], sent, true},
		{"v4 payload in a v6 event", 26, v4, traffic.Flow{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseFlow(tt.id, tt.data)
			if got != tt.want || ok != tt.ok {
				t.Fatalf("got %+v %v, want %+v %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestParseImageName(t *testing.T) {
	const image = `\Device\HarddiskVolume3\Программы\app.exe`
	badRevision := startEvent(3, 1, 1, image)
	badRevision[48] = 7
	tooManyParts := startEvent(3, 1, 1, image)
	tooManyParts[49] = 200
	cut := startEvent(0, 1, 0, image)

	tests := []struct {
		name    string
		version uint8
		data    []byte
		want    string
	}{
		{"v0", 0, startEvent(0, 1, 0, image), image},
		{"v1", 1, startEvent(1, 1, 0, image), image},
		{"v2", 2, startEvent(2, 1, 0, image), image},
		{"v3", 3, startEvent(3, 1, 1, image), image},
		{"v4", 4, startEvent(4, 1, 1, image), image},
		{"v4 with a longer label", 4, startEvent(4, 1, 5, image), image},
		{"v4 without label parts", 4, startEvent(4, 1, 0, image), image},
		{"v3 without a program file", 3, startEvent(3, 1, 1, "Registry"), "Registry"},
		{"future version, same layout", 9, startEvent(9, 1, 1, image), image},
		{"future version, odd text", 9, startEvent(9, 1, 1, "xyz"), ""},
		{"empty", 3, nil, ""},
		{"only a process ID", 0, []byte{1, 0, 0, 0}, ""},
		{"cut before the label", 3, startEvent(3, 1, 1, image)[:50], ""},
		{"cut inside the label", 3, startEvent(3, 1, 5, image)[:60], ""},
		{"cut inside the name", 0, cut[:len(cut)-2], ""},
		{"cut inside a character", 0, cut[:len(cut)-1], ""},
		{"label of unknown revision", 3, badRevision, ""},
		{"label with too many parts", 3, tooManyParts, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseImageName(tt.version, tt.data); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParseProcessID(t *testing.T) {
	if id, ok := parseProcessID([]byte{0x39, 0x30, 0, 0, 0xFF}); id != 12345 || !ok {
		t.Fatalf("got %d %v", id, ok)
	}
	if _, ok := parseProcessID([]byte{1, 2, 3}); ok {
		t.Fatal("read a process ID from 3 bytes")
	}
}

func FuzzParse(f *testing.F) {
	f.Add(uint16(10), uint8(0), networkEvent(1, 2, "1.1.1.1", "10.0.0.2"))
	f.Add(uint16(59), uint8(0), networkEvent(1, 2, "2606::1", "2001::2"))
	for version := range uint8(6) {
		f.Add(uint16(1), version, startEvent(version, 7, 1, `\Device\HarddiskVolume3\a.exe`))
	}
	f.Fuzz(func(t *testing.T, id uint16, version uint8, data []byte) {
		if flow, ok := parseFlow(id, data); ok && flow.Total() == 0 {
			t.Fatal("reported an empty transfer")
		}
		if name := parseImageName(version, data); len(name) > 2*len(data) {
			t.Fatalf("name of %d bytes from %d bytes", len(name), len(data))
		}
		parseProcessID(data)
	})
}
