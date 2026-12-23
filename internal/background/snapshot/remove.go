package snapshot

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/arasovic/pi-worker/internal/runlog"
)

// Remove deletes the run of runID from the store. It deletes only a directory
// holding the snapshot and at most the owner lock, held or free, never a run
// record or a debug log. A failure after the first removal is reported as it
// stands and nothing is restored.
func (s *Store) Remove(runID string) error {
	if s == nil || s.root == "" {
		return fmt.Errorf("remove snapshot (%s): nil store or empty root", runID)
	}
	if _, err := runlog.ParseRunID(runID); err != nil {
		return fmt.Errorf("remove snapshot (%s): %w", runID, err)
	}
	if err := s.removeRun(runID); err != nil {
		return fmt.Errorf("remove snapshot (%s): %w", runID, err)
	}
	return nil
}

func (s *Store) removeRun(runID string) error {
	dir, path := filepath.Join(s.root, runID), snapshotPath(s.root, runID)
	if err := inspectRunDir(dir, "remove"); err != nil {
		return err
	}
	if err := inspectSnapshotFile(path, "remove"); err != nil {
		return err
	}
	files, err := removableFiles(dir)
	if err != nil {
		return err
	}
	for _, file := range files {
		if err := os.Remove(file); err != nil {
			return fmt.Errorf("remove %s: %w", file, err)
		}
	}
	if err := s.syncDir(dir); err != nil {
		return fmt.Errorf("sync run dir %s: %w", dir, err)
	}
	if err := os.Remove(dir); err != nil {
		return fmt.Errorf("remove run dir %s: %w", dir, err)
	}
	if err := s.syncDir(s.root); err != nil {
		return fmt.Errorf("sync root %s: %w", s.root, err)
	}
	return nil
}

// removableFiles lists what Remove deletes in dir, the snapshot first. It
// refuses a directory holding anything else.
func removableFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir) // sorted by name: the lock comes first
	if err != nil {
		return nil, fmt.Errorf("read run dir %s: %w", dir, err)
	}
	files := []string{filepath.Join(dir, runlog.SnapshotFileName)}
	if len(entries) == 2 && entries[0].Name() == runlog.OwnerLockName && entries[0].Type().IsRegular() {
		files = append(files, filepath.Join(dir, runlog.OwnerLockName))
		entries = entries[1:]
	}
	if len(entries) != 1 || entries[0].Name() != runlog.SnapshotFileName {
		return nil, fmt.Errorf("%s does not contain exactly one snapshot.json entry and at most an owner lock", dir)
	}
	return files, nil
}
