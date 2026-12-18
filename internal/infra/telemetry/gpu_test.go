package telemetry

import "testing"

const testLUID = "luid_0x00000000_0x0000e5f1"

func TestBusiestEngineSumsProcessesPerEngine(t *testing.T) {
	values := []counterValue{
		{"pid_1_luid_0x00000000_0x0000E5F1_phys_0_eng_0_engtype_3D", 30},
		{"pid_2_luid_0x00000000_0x0000E5F1_phys_0_eng_0_engtype_3D", 25},
		{"pid_1_luid_0x00000000_0x0000E5F1_phys_0_eng_4_engtype_VideoDecode", 40},
		{"pid_3_luid_0x00000000_0x0000AAAA_phys_0_eng_0_engtype_3D", 90}, // other card
		{"unexpected", 99},
	}
	if got := busiestEngine(values, testLUID); got != 55 {
		t.Fatalf("busiestEngine = %v, want 55", got)
	}
}

func TestBusiestEngineIsCappedAt100(t *testing.T) {
	values := []counterValue{
		{"pid_1_luid_0x00000000_0x0000E5F1_phys_0_eng_0_engtype_3D", 80},
		{"pid_2_luid_0x00000000_0x0000E5F1_phys_0_eng_0_engtype_3D", 30},
	}
	if got := busiestEngine(values, testLUID); got != 100 {
		t.Fatalf("busiestEngine = %v, want 100", got)
	}
}

func TestAdapterMemoryUsedReadsOneCard(t *testing.T) {
	values := []counterValue{
		{"luid_0x00000000_0x0000E5F1_phys_0", 2048},
		{"luid_0x00000000_0x0000AAAA_phys_0", 512},
	}
	if got := adapterMemoryUsed(values, testLUID); got != 2048 {
		t.Fatalf("adapterMemoryUsed = %d, want 2048", got)
	}
}

func TestPrimaryGPUHasMostMemory(t *testing.T) {
	got, ok := primaryGPU([]gpuAdapter{{Name: "integrated", MemoryBytes: 512}, {Name: "discrete", MemoryBytes: 24_000}})
	if !ok || got.Name != "discrete" {
		t.Fatalf("primaryGPU = %+v, want discrete", got)
	}
	if _, ok := primaryGPU(nil); ok {
		t.Fatal("expected no card")
	}
}

func TestFormatLUIDMatchesCounterNames(t *testing.T) {
	if got := formatLUID(0, 0xE5F1); got != testLUID {
		t.Fatalf("formatLUID = %q, want %q", got, testLUID)
	}
}
