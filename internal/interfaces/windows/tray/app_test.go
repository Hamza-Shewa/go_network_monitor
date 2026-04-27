package tray

import (
	"testing"

	apptelemetry "usage_monitor/internal/app/telemetry"
)

func TestNewInitializesBuffers(t *testing.T) {
	app := New(nil, apptelemetry.NewAggregator(apptelemetry.DefaultThresholds()))
	if app == nil {
		t.Fatal("expected app instance")
	}
	if app.updates == nil {
		t.Fatal("expected updates channel")
	}
	if cap(app.updates) == 0 {
		t.Fatal("expected buffered updates channel")
	}
}

func TestIconBytesNotEmpty(t *testing.T) {
	if len(drawSpeedIcon(10*1024, 20*1024*1024)) == 0 {
		t.Fatal("expected icon bytes")
	}
}

func TestIconBytesLookLikeICO(t *testing.T) {
	icon := drawSpeedIcon(10*1024, 20*1024*1024)
	if len(icon) < 6 {
		t.Fatalf("icon length = %d, want ICO header", len(icon))
	}
	if icon[0] != 0 || icon[1] != 0 || icon[2] != 1 || icon[3] != 0 {
		t.Fatalf("icon header = %v, want ICO signature", icon[:4])
	}
}
