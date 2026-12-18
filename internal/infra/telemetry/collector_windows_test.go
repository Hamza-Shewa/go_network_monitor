package telemetry

import (
	"testing"
	"time"
)

// TestCollectOnThisMachine reads the real counters. It checks plausibility, not
// exact values.
func TestCollectOnThisMachine(t *testing.T) {
	gpu, err := NewGPUReader()
	if err != nil {
		t.Logf("no GPU readings here: %v", err)
	} else {
		defer gpu.Close()
	}
	c := NewCollector(nil, gpu)
	if _, err := c.Collect(t.Context()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)

	start := time.Now()
	sample, err := c.Collect(t.Context())
	took := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if took > 500*time.Millisecond {
		t.Errorf("Collect took %s", took)
	}
	if sample.System.MemoryUsedBytes == 0 || sample.System.MemoryTotalBytes < sample.System.MemoryUsedBytes {
		t.Errorf("implausible memory: %+v", sample.System)
	}
	if gpu != nil && (!sample.System.GPUAvailable || sample.System.GPUMemoryUsedBytes > sample.System.GPUMemoryTotalBytes) {
		t.Errorf("implausible GPU: %+v", sample.System)
	}
	t.Logf("took %s; system %+v", took, sample.System)
	for _, i := range sample.Interfaces {
		t.Logf("counted=%-5v %-36s recv=%d", i.Counted, i.Name, i.TotalBytesReceived)
	}
}
