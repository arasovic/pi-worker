package snapshot

import (
	"errors"
	"fmt"
	"path/filepath"
	"syscall"

	"github.com/arasovic/pi-worker/internal/durable"
)

// Replace atomically overwrites the snapshot of an existing run. A failure
// before the rename leaves the previous snapshot in place. A failure after it
// leaves one complete document, old or new. A terminal snapshot gets the disk
// space that Create reserved.
func (s *Store) Replace(snap Snapshot) error {
	if err := snap.Validate(); err != nil {
		return fmt.Errorf("replace snapshot: validate: %w", err)
	}
	encoded, err := encode(snap)
	if err != nil {
		return fmt.Errorf("replace snapshot (%s): encode: %w", snap.RunID, err)
	}
	if err := s.replace(snap, encoded); err != nil {
		return fmt.Errorf("replace snapshot (%s): %w", snap.RunID, err)
	}
	return nil
}

func (s *Store) replace(snap Snapshot, encoded []byte) error {
	dir, path := filepath.Join(s.root, snap.RunID), snapshotPath(s.root, snap.RunID)
	if err := inspectRunDir(dir, "read"); err != nil {
		return err
	}
	if err := inspectSnapshotFile(path, "replace"); err != nil {
		return err
	}
	if snap.Terminal {
		durable.FreeReserve(path)
	}
	err := s.replaceFile(path, encoded)
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		err = &TooLargeError{err.Error()}
	}
	if err != nil {
		return fmt.Errorf("write snapshot %s: %w", path, err)
	}
	if err := s.syncDir(dir); err != nil {
		return fmt.Errorf("sync run dir %s: %w", dir, err)
	}
	return nil
}
