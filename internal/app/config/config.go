package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type Config struct {
	ProbeTarget          string
	PollInterval         time.Duration
	ConfigPath           string
	CreatedDefaultConfig bool
	// DamagedCopy is where an unreadable config was kept before it was replaced
	// with defaults. Empty when the config was fine.
	DamagedCopy string
}

// errDamaged means the file was read but does not hold a valid config.
var errDamaged = errors.New("damaged config")

type fileConfig struct {
	ProbeTarget         string `json:"probeTarget"`
	PollIntervalSeconds int    `json:"pollIntervalSeconds"`
}

func Default() Config {
	return Config{
		ProbeTarget:  "1.1.1.1:443",
		PollInterval: 1 * time.Second,
	}
}

func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(dir, "usage_monitor", "config.json"), nil
}

func LoadOrCreate(path string) (Config, error) {
	if path == "" {
		defaultPath, err := DefaultPath()
		if err != nil {
			return Config{}, err
		}
		path = defaultPath
	}

	loaded, err := Load(path)
	if err == nil {
		loaded.ConfigPath = path
		return loaded, nil
	}

	defaults := Default()
	switch {
	case errors.Is(err, os.ErrNotExist):
	case errors.Is(err, errDamaged):
		defaults.DamagedCopy = path + ".damaged"
		if err := os.Rename(path, defaults.DamagedCopy); err != nil {
			return Config{}, fmt.Errorf("keep damaged config: %w", err)
		}
	default:
		return Config{}, err
	}

	defaults.ConfigPath = path
	defaults.CreatedDefaultConfig = true
	if err := Save(path, defaults); err != nil {
		return Config{}, err
	}

	return defaults, nil
}

func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}

	var file fileConfig
	if err := json.Unmarshal(data, &file); err != nil {
		return Config{}, fmt.Errorf("%w: %w", errDamaged, err)
	}

	loaded := Default()
	if file.ProbeTarget != "" {
		loaded.ProbeTarget = file.ProbeTarget
	}
	if file.PollIntervalSeconds > 0 {
		loaded.PollInterval = time.Duration(file.PollIntervalSeconds) * time.Second
	}

	return loaded, nil
}

func Save(path string, cfg Config) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	file := fileConfig{
		ProbeTarget:         cfg.ProbeTarget,
		PollIntervalSeconds: int(cfg.PollInterval / time.Second),
	}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(path, data, 0o644)
}
