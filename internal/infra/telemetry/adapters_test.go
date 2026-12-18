package telemetry

import "testing"

func TestVPNTrafficIsCountedOnce(t *testing.T) {
	before := []adapterCounters{
		{ID: 1, Name: "Wi-Fi", Hardware: true, Up: true, BytesReceived: 1_000, BytesSent: 100},
		{ID: 2, Name: "WireGuard", Up: true, BytesReceived: 900, BytesSent: 90},
	}
	after := []adapterCounters{
		{ID: 1, Name: "Wi-Fi", Hardware: true, Up: true, BytesReceived: 5_000, BytesSent: 500},
		{ID: 2, Name: "WireGuard", Up: true, BytesReceived: 4_500, BytesSent: 450},
	}

	usage, snapshots := summarizeAdapters(after, indexAdapters(before), 2)

	if usage.BytesReceivedPerSec != 2_000 || usage.BytesSentPerSec != 200 {
		t.Fatalf("rates = %v/%v, want the Wi-Fi rates 2000/200", usage.BytesReceivedPerSec, usage.BytesSentPerSec)
	}
	if usage.TotalBytesReceived != 5_000 || usage.TotalBytesSent != 500 {
		t.Fatalf("totals = %v/%v, want the Wi-Fi totals", usage.TotalBytesReceived, usage.TotalBytesSent)
	}
	if len(snapshots) != 2 || snapshots[1].Counted || snapshots[1].BytesReceivedPerSec != 1_800 {
		t.Fatalf("snapshots = %+v, want the tunnel listed but not counted", snapshots)
	}
}

func TestCountedAdapters(t *testing.T) {
	tests := []struct {
		name     string
		adapters []adapterCounters
		want     []uint64
	}{
		{"two hardware adapters", []adapterCounters{{ID: 1, Hardware: true, Up: true}, {ID: 2, Hardware: true, Up: true}}, []uint64{1, 2}},
		{"unplugged hardware is ignored", []adapterCounters{{ID: 1, Hardware: true}, {ID: 2, Up: true}}, []uint64{2}},
		{"no hardware falls back without loopback", []adapterCounters{{ID: 1, Up: true}, {ID: 2, Up: true, Loopback: true}}, []uint64{1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := countedAdapters(tt.adapters)
			if len(got) != len(tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
			for _, id := range tt.want {
				if !got[id] {
					t.Fatalf("got %v, want %v", got, tt.want)
				}
			}
		})
	}
}

func TestRateIsZeroWhenCounterResetsOrAdapterIsNew(t *testing.T) {
	previous := indexAdapters([]adapterCounters{{ID: 1, BytesReceived: 5_000}})
	current := []adapterCounters{
		{ID: 1, Hardware: true, Up: true, BytesReceived: 10},
		{ID: 2, Hardware: true, Up: true, BytesReceived: 1 << 40},
	}
	if usage, _ := summarizeAdapters(current, previous, 1); usage.BytesReceivedPerSec != 0 {
		t.Fatalf("rate = %v, want 0", usage.BytesReceivedPerSec)
	}
}
