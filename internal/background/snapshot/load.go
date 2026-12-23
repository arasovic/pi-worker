package snapshot

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/arasovic/pi-worker/internal/durable"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// Load reads and validates the snapshot of one run. It follows no symbolic
// link at the run directory or the file, refuses anything but a regular file
// within the size cap and never blocks on what it finds there.
//
// Unknown fields are ignored, so an older binary reads a snapshot a newer one
// wrote. A breaking change bumps SchemaVersion.
func (s *Store) Load(runID string) (Snapshot, error) {
	if s == nil || s.root == "" {
		return Snapshot{}, fmt.Errorf("load snapshot (%s): nil store or empty root", runID)
	}
	if _, err := runlog.ParseRunID(runID); err != nil {
		return Snapshot{}, fmt.Errorf("load snapshot (%s): %w", runID, err)
	}
	snap, err := s.load(runID)
	if err != nil {
		return Snapshot{}, fmt.Errorf("load snapshot (%s): %w", runID, err)
	}
	return snap, nil
}

func (s *Store) load(runID string) (Snapshot, error) {
	path := snapshotPath(s.root, runID)
	if err := checkBeforeOpen(filepath.Join(s.root, runID), path); err != nil {
		return Snapshot{}, err
	}
	s.beforeOpen()
	f, err := openSnapshot(path)
	if err != nil {
		return Snapshot{}, fmt.Errorf("open snapshot %s: %w", path, err)
	}
	defer f.Close()
	if err := checkOpened(f, path); err != nil {
		return Snapshot{}, err
	}
	return decode(f, runID)
}

func checkBeforeOpen(dir, path string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("inspect directory %s: %w", dir, err)
	}
	if err := requireDir(dir, info, "read"); err != nil {
		return err
	}
	info, err = os.Lstat(path)
	// A run directory without a snapshot is a recorded run in a broken state.
	// It must not match fs.ErrNotExist, which means an unknown run.
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("run directory %s exists but holds no snapshot", dir)
	}
	if err != nil {
		return fmt.Errorf("inspect snapshot %s: %w", path, err)
	}
	if err := requireRegular(path, info, "read"); err != nil {
		return err
	}
	return checkSize(path, info.Size())
}

// checkOpened repeats the checks on the file actually opened. Another file
// behind the name is normal, because Replace renames over it.
func checkOpened(f *os.File, path string) error {
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat snapshot %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("snapshot %s is not a regular file", path)
	}
	return checkSize(path, info.Size())
}

func checkSize(path string, size int64) error {
	if size < 0 || size > maxBytes {
		return fmt.Errorf("snapshot %s is too large (%d bytes exceeds %d bytes)", path, size, maxBytes)
	}
	return nil
}

// decode reads exactly one document that belongs to runID and is valid.
func decode(r io.Reader, runID string) (Snapshot, error) {
	dec := json.NewDecoder(io.LimitReader(r, maxBytes))
	var snap Snapshot
	if err := dec.Decode(&snap); err != nil {
		return Snapshot{}, fmt.Errorf("decode: %w", err)
	}
	if err := durable.RequireEnd(dec); err != nil {
		return Snapshot{}, err
	}
	if snap.RunID != runID {
		return Snapshot{}, fmt.Errorf("snapshot runId %.64q does not match requested %s", snap.RunID, runID)
	}
	if err := snap.Validate(); err != nil {
		return Snapshot{}, fmt.Errorf("validate: %w", err)
	}
	return snap, nil
}
