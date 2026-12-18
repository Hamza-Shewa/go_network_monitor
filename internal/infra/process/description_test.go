package process

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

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
	d := &descriptions{start: func(work func()) { work() }, read: func(string) string { reads++; return "" }}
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

func TestWaitingDescriptionsAreLimited(t *testing.T) {
	var works []func()
	reads := 0
	d := &descriptions{start: func(work func()) { works = append(works, work) }, read: func(string) string { reads++; return "" }}
	for i := range 2 * maxWaiting {
		if _, ok := d.of(traffic.AppFromPath(fmt.Sprintf(`C:\%d.exe`, i))); ok {
			t.Fatal("known before it was read")
		}
	}
	if len(d.waiting) != maxWaiting || len(works) != 1 {
		t.Fatalf("%d waiting for %d readers, want %d for 1", len(d.waiting), len(works), maxWaiting)
	}
	works[0]()
	if reads != maxWaiting || len(d.waiting) != 0 {
		t.Fatalf("%d reads, %d still waiting", reads, len(d.waiting))
	}
	d.of(traffic.AppFromPath(`C:\later.exe`))
	if len(works) != 2 {
		t.Fatal("reading did not start again")
	}
}

func TestAFileThatCannotBeReadDoesNotStopTheOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		locked := make(chan struct{})
		d := &descriptions{start: func(work func()) { go work() }, read: func(path string) string {
			if path == `C:\locked.exe` {
				<-locked
			}
			return "Name of " + path
		}}
		d.of(traffic.AppFromPath(`C:\locked.exe`))
		d.of(traffic.AppFromPath(`C:\b.exe`))
		time.Sleep(readTimeout + time.Second)
		d.of(traffic.AppFromPath(`C:\c.exe`)) // any question gets things going again
		synctest.Wait()
		for _, path := range []string{`C:\b.exe`, `C:\c.exe`} {
			if name, ok := d.of(traffic.AppFromPath(path)); !ok || name != "Name of "+path {
				t.Errorf("%s = %q, %v", path, name, ok)
			}
		}
		close(locked)
		synctest.Wait()
		if name, _ := d.of(traffic.AppFromPath(`C:\locked.exe`)); name != `Name of C:\locked.exe` {
			t.Errorf("the late answer was lost: %q", name)
		}
		if d.stuck != 0 || len(d.waiting) != 0 {
			t.Errorf("%d stuck, %d waiting", d.stuck, len(d.waiting))
		}
	})
}

func TestStuckReadsAreLimited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		locked := make(chan struct{})
		running := 0
		d := &descriptions{start: func(work func()) { running++; go work() }, read: func(string) string { <-locked; return "" }}
		for i := range 100 {
			d.of(traffic.AppFromPath(fmt.Sprintf(`C:\%d.exe`, i)))
			time.Sleep(readTimeout + time.Second)
		}
		if running > maxStuck+1 {
			t.Errorf("%d readers for locked files", running)
		}
		close(locked)
	})
}
