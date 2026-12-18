package process

import (
	"fmt"
	"strings"
	"testing"

	"usage_monitor/internal/domain/traffic"
)

func TestCleanDescription(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"normal", "Google Chrome", "Google Chrome"},
		{"spaces and line breaks", "\t Windows\r\n  Explorer ", "Windows Explorer"},
		{"other scripts", "متصفح الويب", "متصفح الويب"},
		{"blank", " \t ", ""},
		{"longest", strings.Repeat("é", 100), strings.Repeat("é", 100)},
		{"too long", strings.Repeat("é", 101), ""},
		{"control character", "Chrome\x07", ""},
		{"hidden direction change", "exe.\u202efdp", ""},
		{"broken text", "a\xff", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cleanDescription(tt.in); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDescriptionIsReadOncePerProgram(t *testing.T) {
	reads := 0
	d := &descriptions{read: func(string) string { reads++; return "" }}
	d.of(traffic.AppFromPath(`C:\A.exe`))
	d.of(traffic.AppFromPath(`c:\a.EXE`))
	if reads != 1 {
		t.Fatalf("%d reads, want 1 even without a description", reads)
	}
	for i := range 2 * maxDescriptions {
		d.of(traffic.AppFromPath(fmt.Sprintf(`C:\%d.exe`, i)))
		if len(d.known) > maxDescriptions {
			t.Fatalf("%d descriptions kept", len(d.known))
		}
	}
}
