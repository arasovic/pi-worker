package snapshot

import (
	"fmt"
	"path/filepath"
)

// Replace atomically overwrites the snapshot of an existing run. A failure
// before the rename leaves the previous snapshot in place. A failure after it
// leaves one complete document, old or new.
func (s *Store) Replace(snap Snapshot) error {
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
	if err := s.replaceFile(path, encoded); err != nil {
		return fmt.Errorf("write snapshot %s: %w", path, err)
	}
	if err := s.syncDir(dir); err != nil {
		return fmt.Errorf("sync run dir %s: %w", dir, err)
	}
	return nil
}
