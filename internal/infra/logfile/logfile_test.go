package logfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogStaysWithinLimitAndKeepsPreviousFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "app.log")
	f, err := Open(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	line := strings.Repeat("x", 39) + "\n"
	for range 5 { // 2 lines fit in 100 bytes
		if _, err := f.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}

	for name, want := range map[string]int{path: 40, path + ".old": 80} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) != want {
			t.Errorf("%s has %d bytes, want %d", filepath.Base(name), len(data), want)
		}
	}
}

func TestReopenAppendsAndCountsExistingSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	if err := os.WriteFile(path, []byte(strings.Repeat("a", 90)), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := Open(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("0123456789ABC")); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "0123456789ABC" {
		t.Fatalf("log = %q, want only the new line after rotation", data)
	}
}
