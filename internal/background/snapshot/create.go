package snapshot

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/arasovic/pi-worker/internal/runlog"
)

// Create stores a new run. The returned owner lock is the caller's: it stays
// open for as long as the caller owns the run. It is taken before the file is
// written, so no reader sees a snapshot whose lock is free while its owner
// lives. A failed Create removes what it added.
func (s *Store) Create(snap Snapshot) (*os.File, error) {
	if s == nil || s.root == "" {
		return nil, fmt.Errorf("create snapshot: nil store or empty root")
	}
	if err := snap.Validate(); err != nil {
		return nil, fmt.Errorf("create snapshot: validate: %w", err)
	}
	encoded, err := encode(snap)
	if err != nil {
		return nil, fmt.Errorf("create snapshot (%s): encode: %w", snap.RunID, err)
	}
	lock, err := s.create(snap.RunID, encoded)
	if err != nil {
		return nil, fmt.Errorf("create snapshot (%s): %w", snap.RunID, err)
	}
	return lock, nil
}

// creation is a Create that owns a new run directory, and so knows what to
// take away again when a later step fails.
type creation struct {
	store *Store
	dir   string
	path  string
	lock  *os.File // nil until acquired
}

func (s *Store) create(runID string, encoded []byte) (*os.File, error) {
	if err := prepareRoot(s.root); err != nil {
		return nil, err
	}
	c, err := s.claimRunDir(runID)
	if err != nil {
		return nil, err
	}
	if err := c.writeSnapshot(encoded); err != nil {
		return nil, err
	}
	if err := s.syncDir(c.dir); err != nil {
		return nil, fmt.Errorf("sync run dir %s: %w", c.dir, c.abort(err))
	}
	if err := s.syncDir(s.root); err != nil {
		return nil, fmt.Errorf("sync root %s: %w", s.root, c.abort(err))
	}
	return c.lock, nil
}

// prepareRoot makes root an owner-only directory that is not a symbolic link.
func prepareRoot(root string) error {
	info, err := os.Lstat(root)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(root, 0o700); err != nil {
			return fmt.Errorf("mkdir all root %s: %w", root, err)
		}
		info, err = os.Lstat(root) // something else may have won the race
	}
	if err != nil {
		return fmt.Errorf("stat root %s: %w", root, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return symlinkError(root, "write")
	}
	if !info.IsDir() {
		return fmt.Errorf("root %s exists but is not a directory", root)
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return fmt.Errorf("chmod root %s: %w", root, err)
	}
	return nil
}

// claimRunDir creates the run directory, which must not exist, and takes its
// owner lock.
func (s *Store) claimRunDir(runID string) (*creation, error) {
	c := &creation{store: s, dir: filepath.Join(s.root, runID), path: snapshotPath(s.root, runID)}
	if err := os.Mkdir(c.dir, 0o700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("run directory %s already exists", c.dir)
		}
		return nil, fmt.Errorf("mkdir run dir %s: %w", c.dir, err)
	}
	if err := os.Chmod(c.dir, 0o700); err != nil {
		return nil, errors.Join(fmt.Errorf("chmod run dir %s: %w", c.dir, err), c.abort(nil))
	}
	lock, err := runlog.AcquireOwnerLock(c.dir)
	if err != nil {
		return nil, c.abort(err)
	}
	c.lock = lock
	return c, nil
}

func (c *creation) writeSnapshot(encoded []byte) error {
	f, err := c.store.openNew(c.path)
	if err != nil {
		return fmt.Errorf("open snapshot %s: %w", c.path, c.abort(err))
	}
	if step, failure, closeErr := writeSyncClose(f, encoded); failure != nil {
		return fmt.Errorf("%s snapshot %s: %w", step, c.path, c.abort(errors.Join(closeErr, failure)))
	}
	return nil
}

// abort removes exactly the entries this Create added, syncs the root and only
// then releases the lock. It returns cause joined after whatever the removal
// itself failed on, or nil when there is neither.
func (c *creation) abort(cause error) error {
	var errs []error
	remove := func(path string) {
		if err := c.store.remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	remove(c.path)
	if c.lock != nil {
		defer c.lock.Close()
		remove(filepath.Join(c.dir, runlog.OwnerLockName))
	}
	remove(c.dir)
	if err := c.store.syncDir(c.store.root); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(append(errs, cause)...)
}
