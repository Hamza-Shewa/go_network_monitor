package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadOrCreateCreatesDefaultConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	cfg, err := LoadOrCreate(path)
	if err != nil {
		t.Fatalf("LoadOrCreate() error = %v", err)
	}
	if !cfg.CreatedDefaultConfig {
		t.Fatal("expected default config to be created")
	}
	if cfg.ProbeTarget != Default().ProbeTarget {
		t.Fatalf("ProbeTarget = %q, want default", cfg.ProbeTarget)
	}
	if cfg.PollInterval != Default().PollInterval {
		t.Fatalf("PollInterval = %s, want %s", cfg.PollInterval, Default().PollInterval)
	}
}

func TestSaveAndLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	original := Config{
		ProbeTarget:  "8.8.8.8:53",
		PollInterval: 5 * time.Second,
	}
	if err := Save(path, original); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded.ProbeTarget != original.ProbeTarget {
		t.Fatalf("ProbeTarget = %q, want %q", loaded.ProbeTarget, original.ProbeTarget)
	}
	if loaded.PollInterval != original.PollInterval {
		t.Fatalf("PollInterval = %s, want %s", loaded.PollInterval, original.PollInterval)
	}
}

func TestLoadOrCreateRecoversFromDamagedConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	damaged := []byte(`{"probeTarget": "8.8`)
	if err := os.WriteFile(path, damaged, 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadOrCreate(path)
	if err != nil {
		t.Fatalf("LoadOrCreate() error = %v, want defaults", err)
	}
	if cfg.ProbeTarget != Default().ProbeTarget || cfg.PollInterval != Default().PollInterval {
		t.Fatalf("got %+v, want defaults", cfg)
	}
	kept, err := os.ReadFile(path + ".damaged")
	if err != nil {
		t.Fatalf("damaged config was not kept: %v", err)
	}
	if string(kept) != string(damaged) {
		t.Fatalf("kept copy = %q, want the original bytes", kept)
	}
	if _, err := Load(path); err != nil {
		t.Fatalf("config on disk is still unreadable: %v", err)
	}
}
