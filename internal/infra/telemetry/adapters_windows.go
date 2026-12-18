package telemetry

import (
	"errors"
	"net"

	"golang.org/x/sys/windows"
)

// hardwareInterface is the first bit of MIB_IF_ROW2.InterfaceAndOperStatusFlags.
const hardwareInterface = 1 << 0

func readAdapters() ([]adapterCounters, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}

	adapters := make([]adapterCounters, 0, len(interfaces))
	var lastErr error
	for _, i := range interfaces {
		row := windows.MibIfRow2{InterfaceIndex: uint32(i.Index)}
		if err := windows.GetIfEntry2Ex(windows.MibIfEntryNormal, &row); err != nil {
			// An adapter can vanish between the two calls; the rest still count.
			lastErr = err
			continue
		}
		adapters = append(adapters, adapterCounters{
			ID:              row.InterfaceLuid,
			Name:            i.Name,
			Hardware:        row.InterfaceAndOperStatusFlags&hardwareInterface != 0,
			Up:              row.OperStatus == windows.IfOperStatusUp,
			Loopback:        i.Flags&net.FlagLoopback != 0,
			BytesReceived:   row.InOctets,
			BytesSent:       row.OutOctets,
			PacketsReceived: row.InUcastPkts,
			PacketsSent:     row.OutUcastPkts,
			ErrorsReceived:  row.InErrors,
			ErrorsSent:      row.OutErrors,
			DroppedReceived: row.InDiscards,
			DroppedSent:     row.OutDiscards,
		})
	}
	if len(adapters) == 0 {
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, errors.New("no network adapters reported")
	}

	return adapters, nil
}
