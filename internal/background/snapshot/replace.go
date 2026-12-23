package snapshot

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/arasovic/pi-worker/internal/runlog"
)

// Replace atomically overwrites the snapshot of an existing run. A failure
// before the rename leaves the previous snapshot in place. A failure after it
// leaves one complete document, old or new.
func (s *Store) Replace(snap Snapshot) error {
	if s == nil || s.root == "" {
		return fmt.Errorf("replace snapshot: nil store or empty root")
	}
	if err := snap.Validate(); err != nil {
		return fmt.Errorf("replace snapshot: validate: %w", err)
	}
	encoded, err := encode(snap)
	if err != nil {
		return fmt.Errorf("replace snapshot (%s): encode: %w", snap.RunID, err)
	}
	if err := s.replace(snap.RunID, encoded); err != nil {
		return fmt.Errorf("replace snapshot (%s): %w", snap.RunID, err)
	}
	return nil
}

func (s *Store) replace(runID string, encoded []byte) error {
	dir, path := filepath.Join(s.root, runID), snapshotPath(s.root, runID)
	if err := inspectRunDir(dir, "read"); err != nil {
		return err
	}
	if err := inspectSnapshotFile(path, "replace"); err != nil {
		return err
	}
	temp, err := s.writeTemp(dir, encoded)
	if err != nil {
		return err
	}
	// Look again, as close to the rename as possible.
	if err := recheckTarget(path); err != nil {
		return errors.Join(err, s.removeTemp(temp))
	}
	if err := s.rename(temp, path); err != nil {
		return fmt.Errorf("rename %s → %s: %w", temp, path, errors.Join(s.removeTemp(temp), err))
	}
	if err := s.syncDir(dir); err != nil {
		return fmt.Errorf("sync run dir %s: %w", dir, err)
	}
	return nil
}

// writeTemp writes encoded to a new owner-only file in dir and returns its
// path. It leaves no file behind when it fails.
func (s *Store) writeTemp(dir string, encoded []byte) (string, error) {
	f, err := s.createTemp(dir, runlog.SnapshotTempPattern)
	if err != nil {
		return "", fmt.Errorf("create temp file %s: %w", dir, err)
	}
	name := f.Name()
	if err := f.Chmod(0o600); err != nil {
		closeErr := f.Close()
		return "", fmt.Errorf("chmod temp file %s: %w", name, errors.Join(closeErr, s.removeTemp(name), err))
	}
	if step, failure, closeErr := writeSyncClose(f, encoded); failure != nil {
		return "", fmt.Errorf("%s temp file %s: %w", step, name, errors.Join(failure, closeErr, s.removeTemp(name)))
	}
	return name, nil
}

func recheckTarget(path string) error {
	info, err := os.Lstat(path)
	switch {
	case err != nil:
		return err
	case info.Mode()&fs.ModeSymlink != 0:
		return symlinkError(path, "replace")
	case !info.Mode().IsRegular():
		return fmt.Errorf("%s is not a regular file", path)
	}
	return nil
}

// removeTemp removes a temporary file. One already gone is not a failure.
func (s *Store) removeTemp(path string) error {
	if err := s.remove(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
