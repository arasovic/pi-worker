// Package config provides the versioned personal configuration document
// for pi-worker, storing the default model selector and machine-owned
// model-worker limit while remaining provider-neutral.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/arasovic/pi-worker/internal/pi"
)

// schemaVersion is the current supported document version.
const schemaVersion = 2

// Config is the personal configuration document for pi-worker.
type Config struct {
	SchemaVersion   int    `json:"schemaVersion"`
	DefaultModel    string `json:"defaultModel"`
	MaxModelWorkers int    `json:"maxModelWorkers"`
}

// empty returns the configuration of a machine with no document.
func empty() Config {
	return Config{SchemaVersion: schemaVersion, MaxModelWorkers: 3}
}

// UserDir returns the default configuration directory for pi-worker.
func UserDir() (string, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "pi-worker"), nil
}

// UserPath returns the default location of the personal configuration file
// inside the current user's configuration directory.
func UserPath() (string, error) {
	dir, err := UserDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

// AdmissionDir returns the directory of the admission gate that belongs to the
// configuration document at configPath.
func AdmissionDir(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "admission")
}

// validate requires schema version 2, a positive worker limit and, unless it is
// empty, a default model of the form provider/id. The provider ends at the first
// slash. The id is not inspected: the catalog decides which names exist.
func validate(cfg Config) error {
	if cfg.SchemaVersion != schemaVersion {
		return fmt.Errorf("unsupported schemaVersion %d: want %d", cfg.SchemaVersion, schemaVersion)
	}
	if cfg.MaxModelWorkers <= 0 {
		return fmt.Errorf("maxModelWorkers must be positive, got %d", cfg.MaxModelWorkers)
	}
	if cfg.DefaultModel == "" {
		return nil
	}
	model := cfg.DefaultModel
	if !strings.Contains(model, "/") {
		return fmt.Errorf("invalid defaultModel %q: must be provider/id", model)
	}
	if _, _, ok := pi.SplitModelSelector(model); !ok {
		return fmt.Errorf("invalid defaultModel %q: provider and id must both be non-empty", model)
	}
	return nil
}
