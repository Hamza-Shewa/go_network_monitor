package config

import (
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
