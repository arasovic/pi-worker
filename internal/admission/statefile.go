package admission

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/arasovic/pi-worker/internal/durable"
)

// maxStateBytes bounds the state file a load reads. A real one is a few
// kilobytes.
const maxStateBytes int64 = 32 << 20

// stateFile is the state.json of one state directory. Callers hold the lock of
// the directory.
type stateFile struct {
	root string
	// beforeOpen runs between the check of the file and its open. A test swaps
	// the file there.
	beforeOpen func()
}

func newStateFile(root string) stateFile {
	return stateFile{root: root, beforeOpen: func() {}}
}

func (f stateFile) path() string {
	return filepath.Join(f.root, "state.json")
}

// load reads and validates the state. Only a missing file is an empty state. A
// symbolic link, another kind of file, an oversized or a corrupt document is an
// error, and the file is left as it is.
func (f stateFile) load() (state, error) {
	path := f.path()
	before, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return emptyState(), nil
	}
	if err != nil {
		return state{}, fmt.Errorf("load admission state %s: %w", path, err)
	}
	if before.Mode()&os.ModeSymlink != 0 {
		return state{}, fmt.Errorf("load admission state %s: refusing to read through a symbolic link", path)
	}
	if !before.Mode().IsRegular() {
		return state{}, fmt.Errorf("load admission state %s: state is not a regular file", path)
	}
	if err := checkStateSize(path, before.Size()); err != nil {
		return state{}, err
	}

	f.beforeOpen()

	file, err := durable.OpenNoFollow(path)
	if err != nil {
		return state{}, fmt.Errorf("load admission state %s: open state: %w", path, err)
	}
	defer file.Close()

	// The name can change between the check and the open, and the file can
	// grow, so the open file is checked again.
	opened, err := file.Stat()
	if err != nil {
		return state{}, fmt.Errorf("load admission state %s: %w", path, err)
	}
	if !opened.Mode().IsRegular() || !os.SameFile(before, opened) {
		return state{}, fmt.Errorf("load admission state %s: state changed before reading", path)
	}
	if err := checkStateSize(path, opened.Size()); err != nil {
		return state{}, err
	}

	var s state
	if err := durable.DecodeStrict(io.LimitReader(file, maxStateBytes), &s); err != nil {
		return state{}, fmt.Errorf("load admission state %s: %v", path, err)
	}
	if err := s.validate(); err != nil {
		return state{}, fmt.Errorf("load admission state %s: %w", path, err)
	}
	return s, nil
}

func checkStateSize(path string, size int64) error {
	if size < 0 || size > maxStateBytes {
		return fmt.Errorf("load admission state %s: state is too large (%d bytes exceeds %d bytes)", path, size, maxStateBytes)
	}
	return nil
}

// save replaces the state file and syncs its directory. It validates s first and
// refuses to replace a symbolic link. A failed save keeps the previous state.
func (f stateFile) save(s state) error {
	path := f.path()
	if err := s.validate(); err != nil {
		return fmt.Errorf("save admission state %s: %w", path, err)
	}
	info, err := os.Lstat(path)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("save admission state %s: refusing to replace or write through a symbolic link", path)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("save admission state %s: inspect path: %w", path, err)
	}

	if err := os.MkdirAll(f.root, 0o700); err != nil {
		return fmt.Errorf("save admission state %s: create directory: %w", path, err)
	}
	if err := os.Chmod(f.root, 0o700); err != nil {
		return fmt.Errorf("save admission state %s: set directory permissions: %w", path, err)
	}
	data, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("save admission state %s: encode: %w", path, err)
	}
	if err := durable.ReplaceFile(path, append(data, '\n')); err != nil {
		return fmt.Errorf("save admission state %s: %w", path, err)
	}
	if err := durable.SyncDir(f.root); err != nil {
		return fmt.Errorf("save admission state %s: sync parent directory: %w", path, err)
	}
	return nil
}
