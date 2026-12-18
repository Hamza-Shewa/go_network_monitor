package telemetry

import (
	"fmt"
	"strings"
)

// gpuAdapter is a physical graphics card. LUID matches the adapter part of the
// performance counter instance names.
type gpuAdapter struct {
	LUID        string
	Name        string
	MemoryBytes uint64
}

type counterValue struct {
	Instance string
	Value    float64
}

func formatLUID(high, low uint32) string {
	return fmt.Sprintf("luid_0x%08x_0x%08x", high, low)
}

// primaryGPU picks the card with the most dedicated memory, which is the
// discrete card on machines that also have integrated graphics.
func primaryGPU(adapters []gpuAdapter) (gpuAdapter, bool) {
	var best gpuAdapter
	found := false
	for _, a := range adapters {
		if !found || a.MemoryBytes > best.MemoryBytes {
			best, found = a, true
		}
	}
	return best, found
}

// busiestEngine reports the load of the busiest engine on one card, the figure
// Task Manager shows. Windows reports one value per process and engine, so the
// values are first summed per engine.
func busiestEngine(values []counterValue, luid string) float64 {
	engines := make(map[string]float64)
	for _, v := range values {
		// pid_1234_luid_0x00000000_0x0000E5F1_phys_0_eng_0_engtype_3D
		_, engine, ok := strings.Cut(strings.ToLower(v.Instance), "_luid_")
		if !ok {
			continue
		}
		engine = "luid_" + engine
		if strings.HasPrefix(engine, luid+"_") {
			engines[engine] += v.Value
		}
	}

	busiest := 0.0
	for _, load := range engines {
		busiest = max(busiest, load)
	}
	return min(busiest, 100)
}

func adapterMemoryUsed(values []counterValue, luid string) uint64 {
	var used float64
	for _, v := range values {
		if strings.HasPrefix(strings.ToLower(v.Instance), luid+"_") {
			used += v.Value
		}
	}
	return uint64(max(used, 0))
}
