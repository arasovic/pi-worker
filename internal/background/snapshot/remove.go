package snapshot

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/arasovic/pi-worker/internal/durable"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// Remove deletes the run of runID from the store, also one whose Create or
// Replace was killed half way. It deletes only a directory that holds nothing
// but their files, never a run record or a debug log. The owner lock may be
// held. A failure after the first removal is reported as it stands and nothing
// is restored.
func (s *Store) Remove(runID string) error {
	if _, err := runlog.ParseRunID(runID); err != nil {
		return fmt.Errorf("remove snapshot (%s): %w", runID, err)
	}
	if err := s.removeRun(runID); err != nil {
		return fmt.Errorf("remove snapshot (%s): %w", runID, err)
	}
	return nil
}

func (s *Store) removeRun(runID string) error {
	dir := filepath.Join(s.root, runID)
	if err := inspectRunDir(dir, "remove"); err != nil {
		return err
	}
	if err := inspectSnapshotFile(snapshotPath(s.root, runID), "remove"); err != nil && !errors.Is(err, fs.ErrNotExist) {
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

// removableFiles lists what Remove deletes in dir, the snapshot before the
// owner lock. It refuses a directory holding anything else.
func removableFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read run dir %s: %w", dir, err)
	}
	var files []string
	// The names are sorted, so snapshot.json comes before owner.lock backwards.
	for _, entry := range slices.Backward(entries) {
		name := entry.Name()
		known := name == runlog.SnapshotFileName || name == runlog.OwnerLockName || durable.IsTemp(name, runlog.SnapshotFileName)
		if !known || !entry.Type().IsRegular() {
			return nil, fmt.Errorf("%s holds %q, which the snapshot store did not write", dir, name)
		}
		files = append(files, filepath.Join(dir, name))
	}
	return files, nil
}
