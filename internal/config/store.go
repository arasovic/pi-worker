package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/arasovic/pi-worker/internal/durable"
)

// errDanglingConfigLink is a config.json that is a symbolic link to nothing. It
// must not be read as a missing file.
var errDanglingConfigLink = errors.New("config path is a symbolic link whose target does not exist")

// Load reads and validates the document at path. It rejects unknown fields,
// trailing data and unknown schema versions. A missing file is the not-exist
// error. A dangling link at path is a different error, and the link stays.
func Load(path string) (Config, error) {
	f, err := openConfig(path)
	if err != nil {
		return Config{}, fmt.Errorf("load config: %w", err)
	}
	defer f.Close()
	return loadFile(path, f)
}

// LoadOrEmpty is Load with a missing file read as the empty configuration.
func LoadOrEmpty(path string) (Config, error) {
	cfg, err := Load(path)
	if errors.Is(err, fs.ErrNotExist) {
		return empty(), nil
	}
	return cfg, err
}

// Update saves the configuration at path with apply's change. It reads the
// file immediately before writing, so that a change made since the caller last
// looked is kept. Nothing locks the two steps: of two updates in the same
// instant, one can be lost.
func Update(path string, apply func(*Config)) error {
	cfg, err := LoadOrEmpty(path)
	if err != nil {
		return err
	}
	apply(&cfg)
	return Save(path, cfg)
}

// openConfig opens the document at path and tells a missing file from a
// dangling link at path. A symlinked parent directory resolves as usual.
func openConfig(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err == nil {
		return f, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	// The open followed the path. Only Lstat on the entry itself tells an absent
	// name, which keeps the not-exist error, from a link to nothing.
	info, lerr := os.Lstat(path)
	if lerr != nil && !errors.Is(lerr, fs.ErrNotExist) {
		return nil, lerr
	}
	if lerr == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, &fs.PathError{Op: "open", Path: path, Err: errDanglingConfigLink}
	}
	return nil, err
}

// wireConfig is the document on disk. MaxModelWorkers is raw, so that absent,
// null and a wrong type are told apart.
type wireConfig struct {
	SchemaVersion   int             `json:"schemaVersion"`
	DefaultModel    string          `json:"defaultModel"`
	MaxModelWorkers json.RawMessage `json:"maxModelWorkers"`
}

// loadFile decodes and validates the document that was opened at path.
func loadFile(path string, r io.Reader) (Config, error) {
	var wire wireConfig
	if err := durable.DecodeStrict(r, &wire); err != nil {
		return Config{}, fmt.Errorf("load config %s: %w", path, err)
	}

	var cfg Config
	switch wire.SchemaVersion {
	case 1:
		// Schema 1 permits only schemaVersion and defaultModel.
		if wire.MaxModelWorkers != nil {
			return Config{}, fmt.Errorf("load config %s: maxModelWorkers is not valid in schema version 1", path)
		}
		cfg = Config{
			SchemaVersion:   2,
			DefaultModel:    wire.DefaultModel,
			MaxModelWorkers: 3,
		}
	case 2:
		if wire.MaxModelWorkers == nil {
			return Config{}, fmt.Errorf("load config %s: maxModelWorkers is required in schema version 2", path)
		}
		if isJSONNull(wire.MaxModelWorkers) {
			return Config{}, fmt.Errorf("load config %s: maxModelWorkers is required in schema version 2, got null", path)
		}
		mw, err := parsePositiveInt(wire.MaxModelWorkers)
		if err != nil {
			return Config{}, fmt.Errorf("load config %s: maxModelWorkers must be a positive integer: %w", path, err)
		}
		cfg = Config{
			SchemaVersion:   2,
			DefaultModel:    wire.DefaultModel,
			MaxModelWorkers: mw,
		}
	default:
		return Config{}, fmt.Errorf("load config %s: unsupported schemaVersion %d", path, wire.SchemaVersion)
	}

	if err := validate(cfg); err != nil {
		return Config{}, fmt.Errorf("load config %s: %w", path, err)
	}
	return cfg, nil
}

// isJSONNull reports whether raw is a JSON null literal.
func isJSONNull(raw json.RawMessage) bool {
	return string(bytes.TrimSpace(raw)) == "null"
}

// parsePositiveInt decodes raw as a JSON integer above zero.
func parsePositiveInt(raw json.RawMessage) (int, error) {
	var v int
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0, fmt.Errorf("%s: not an integer", string(raw))
	}
	if v <= 0 {
		return 0, fmt.Errorf("%d: not positive", v)
	}
	return v, nil
}

// Save validates cfg and writes it to path atomically, creating parent
// directories. A symbolic link at path is refused before anything is touched:
// Save never replaces a link it saw, and never writes through one. The check
// is not a lock. A link put there afterwards is replaced by the rename.
func Save(path string, cfg Config) error {
	return newSaver().save(path, cfg)
}

// saver holds the directory operations of Save, so a test can make one fail.
type saver struct {
	chmodDir func(string, os.FileMode) error
	syncDir  func(string) error
}

func newSaver() saver {
	return saver{chmodDir: os.Chmod, syncDir: durable.SyncDir}
}

func (s saver) save(path string, cfg Config) error {
	if err := validate(cfg); err != nil {
		return fmt.Errorf("save config %s: %w", path, err)
	}
	// Refuse a link at path, dangling or not, before anything changes: replacing
	// it would undo the user's arrangement and writing through it would
	// overwrite its target. A symlinked parent directory is fine.
	info, err := os.Lstat(path)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("save config %s: refusing to replace or write through a symbolic link", path)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("save config %s: inspect path: %w", path, err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("save config %s: create directory: %w", path, err)
	}
	userPath, err := UserPath()
	if err == nil && filepath.Clean(path) == filepath.Clean(userPath) {
		if err := s.chmodDir(dir, 0o700); err != nil {
			return fmt.Errorf("save config %s: set directory permissions: %w", path, err)
		}
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("save config %s: encode: %w", path, err)
	}
	data = append(data, '\n')

	if err := durable.ReplaceFile(path, data); err != nil {
		return fmt.Errorf("save config %s: %w", path, err)
	}
	if err := s.syncDir(dir); err != nil {
		return fmt.Errorf("save config %s: sync parent directory: %w", path, err)
	}
	return nil
}
