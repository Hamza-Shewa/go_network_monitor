package telemetry

import domaintelemetry "usage_monitor/internal/domain/telemetry"

// adapterCounters is one network adapter with its counters since boot.
type adapterCounters struct {
	ID       uint64
	Name     string
	Hardware bool
	Up       bool
	Loopback bool

	BytesReceived   uint64
	BytesSent       uint64
	PacketsReceived uint64
	PacketsSent     uint64
	ErrorsReceived  uint64
	ErrorsSent      uint64
	DroppedReceived uint64
	DroppedSent     uint64
}

// countedAdapters picks the adapters whose traffic makes up the machine total.
// A VPN or virtual switch repeats bytes that also cross the hardware adapter,
// so only hardware counts. With no working hardware adapter, everything except
// loopback counts, so that unusual setups still show traffic.
func countedAdapters(adapters []adapterCounters) map[uint64]bool {
	counted := make(map[uint64]bool)
	for _, a := range adapters {
		if a.Hardware && a.Up && !a.Loopback {
			counted[a.ID] = true
		}
	}
	if len(counted) > 0 {
		return counted
	}
	for _, a := range adapters {
		if a.Up && !a.Loopback {
			counted[a.ID] = true
		}
	}
	return counted
}

func summarizeAdapters(current []adapterCounters, previous map[uint64]adapterCounters, elapsed float64) (domaintelemetry.NetworkUsage, []domaintelemetry.InterfaceSnapshot) {
	var usage domaintelemetry.NetworkUsage
	counted := countedAdapters(current)
	snapshots := make([]domaintelemetry.InterfaceSnapshot, 0, len(current))

	for _, a := range current {
		snapshot := domaintelemetry.InterfaceSnapshot{
			Name:               a.Name,
			Counted:            counted[a.ID],
			TotalBytesReceived: a.BytesReceived,
			TotalBytesSent:     a.BytesSent,
			PacketsReceived:    a.PacketsReceived,
			PacketsSent:        a.PacketsSent,
			ErrorsReceived:     a.ErrorsReceived,
			ErrorsSent:         a.ErrorsSent,
			DroppedReceived:    a.DroppedReceived,
			DroppedSent:        a.DroppedSent,
		}
		if before, ok := previous[a.ID]; ok {
			snapshot.BytesReceivedPerSec = bytesPerSecond(a.BytesReceived, before.BytesReceived, elapsed)
			snapshot.BytesSentPerSec = bytesPerSecond(a.BytesSent, before.BytesSent, elapsed)
		}
		if snapshot.Counted {
			usage.BytesReceivedPerSec += snapshot.BytesReceivedPerSec
			usage.BytesSentPerSec += snapshot.BytesSentPerSec
			usage.TotalBytesReceived += snapshot.TotalBytesReceived
			usage.TotalBytesSent += snapshot.TotalBytesSent
		}
		snapshots = append(snapshots, snapshot)
	}

	return usage, snapshots
}

func bytesPerSecond(current, previous uint64, elapsedSeconds float64) float64 {
	if elapsedSeconds <= 0 || current < previous {
		return 0
	}

	return float64(current-previous) / elapsedSeconds
}

func indexAdapters(adapters []adapterCounters) map[uint64]adapterCounters {
	indexed := make(map[uint64]adapterCounters, len(adapters))
	for _, a := range adapters {
		indexed[a.ID] = a
	}

	return indexed
}
