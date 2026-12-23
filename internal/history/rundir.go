package history

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/arasovic/pi-worker/internal/durable"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// removeRunDir deletes one run directory through parent, the opened directory
// it sits in. It never removes a tree: it removes the entries it knows by name
// and then the empty directory. The order of the checks matters:
//
//   - The name is a run id and, by Lstat, a real directory.
//   - Freshness: a run that could not be read when chosen, whose directory has
//     changed within the grace window, is spared as unreadable.
//   - The directory opened as its own root is the one the Lstat saw, so a name
//     swapped for a link in between is refused.
//   - The owner lock is taken without waiting and held through the deletes. A
//     run whose lock is held elsewhere is spared as running. Both spares come
//     before identity, because keeping destroys nothing.
//   - Identity: the same directory and modification time as when chosen. The
//     size of a directory says nothing about its content.
//   - Every entry is known, at both levels, before the first one is removed.
//
// An entry that appears after that scan stays. Removing the directory then
// fails because it is not empty.
func removeRunDir(parent *os.Root, run runlog.Run, listed os.FileInfo) (spared, error) {
	name := filepath.Base(run.Path)
	if _, err := runlog.ParseRunID(name); err != nil {
		return "", fmt.Errorf("refusing to delete %q: not a run directory", run.Path)
	}
	info, err := parent.Lstat(name)
	if err != nil {
		return "", fmt.Errorf("refusing to delete %q: cannot be examined: %v", run.Path, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("refusing to delete %q: not a directory", run.Path)
	}
	if run.Outcome == runlog.OutcomeUnknown && fresh(info) {
		return sparedUnreadable, nil
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if now, err := root.Stat("."); err != nil || !os.SameFile(now, info) {
		return "", runDirChanged(run.Path)
	}

	lock, busy, err := lockOwner(root, run.Path)
	if err != nil {
		return "", err
	}
	if busy {
		return sparedRunning, nil
	}
	if lock != nil {
		defer lock.Close()
	}
	if listed == nil || !os.SameFile(listed, info) || !listed.ModTime().Equal(info.ModTime()) {
		return "", runDirChanged(run.Path)
	}

	contents, err := scanRunDir(root)
	if err != nil {
		return "", fmt.Errorf("refusing to delete %q: %w", run.Path, err)
	}
	defer contents.close()
	if err := contents.remove(root); err != nil {
		return "", err
	}
	// The lock goes last, so that the run stays claimed while it is deleted.
	if lock != nil {
		if err := root.Remove(runlog.OwnerLockName); err != nil {
			return "", err
		}
		lock.Close()
	}
	return "", parent.Remove(name)
}

func runDirChanged(path string) error {
	return fmt.Errorf("refusing to delete %q: no longer the run directory that was listed", path)
}

// lockOwner takes the owner lock of the run directory root without waiting.
// busy means another holder has it. A directory without a lock file has
// nothing to take. The caller closes a returned lock.
func lockOwner(root *os.Root, path string) (lock *os.File, busy bool, err error) {
	info, err := root.Lstat(runlog.OwnerLockName)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("refusing to delete %q: cannot examine its owner lock: %v", path, err)
	case !info.Mode().IsRegular():
		return nil, false, fmt.Errorf("refusing to delete %q: its owner lock is not a regular file", path)
	}
	lock, err = root.OpenFile(runlog.OwnerLockName, os.O_RDONLY, 0)
	if err != nil {
		return nil, false, err
	}
	taken, err := runlog.TryLockOwner(lock)
	if err != nil || !taken {
		lock.Close()
		if err != nil {
			return nil, false, fmt.Errorf("refusing to delete %q: %v", path, err)
		}
		return nil, true, nil
	}
	return lock, false, nil
}

// runDir is the content of a run directory, read and checked whole before any
// of it is removed.
type runDir struct {
	entries []fs.DirEntry
	// workers are the worker-<n> transcript directories among the entries.
	workers map[string]workerDir
}

type workerDir struct {
	root  *os.Root
	files []string
}

// scanRunDir accepts the files a supervisor writes, as regular files or links,
// and worker directories. Anything else refuses the whole run directory.
func scanRunDir(root *os.Root) (runDir, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return runDir{}, fmt.Errorf("cannot be read: %v", err)
	}
	scanned := runDir{entries: entries, workers: make(map[string]workerDir)}
	for _, entry := range entries {
		name := entry.Name()
		if _, ok := runlog.ParseWorkerDirName(name); ok && entry.IsDir() {
			worker, err := openWorkerDir(root, name)
			if err != nil {
				scanned.close()
				return runDir{}, err
			}
			scanned.workers[name] = worker
			continue
		}
		if !knownEntry(name) || (!entry.Type().IsRegular() && entry.Type()&fs.ModeSymlink == 0) {
			scanned.close()
			return runDir{}, fmt.Errorf("unexpected entry %q", name)
		}
	}
	return scanned, nil
}

// knownEntry reports whether a supervisor writes a file of this name, a
// snapshot replacement stage it may have left behind included.
func knownEntry(name string) bool {
	switch name {
	case runlog.RecordFileName, runlog.SnapshotFileName, runlog.DebugLogFileName, runlog.OwnerLockName:
		return true
	}
	return durable.IsTemp(name, runlog.SnapshotFileName)
}

// openWorkerDir opens one transcript directory as its own root and checks that
// it is the directory the Lstat saw. It may hold regular .jsonl files only.
func openWorkerDir(run *os.Root, name string) (workerDir, error) {
	info, err := run.Lstat(name)
	if err != nil {
		return workerDir{}, err
	}
	if !info.IsDir() {
		return workerDir{}, fmt.Errorf("unexpected entry %q", name)
	}
	root, err := run.OpenRoot(name)
	if err != nil {
		return workerDir{}, err
	}
	if now, err := root.Stat("."); err != nil || !os.SameFile(now, info) {
		root.Close()
		return workerDir{}, fmt.Errorf("%q is no longer the directory that was read", name)
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		root.Close()
		return workerDir{}, err
	}
	worker := workerDir{root: root, files: make([]string, 0, len(entries))}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), runlog.TranscriptSuffix) {
			root.Close()
			return workerDir{}, fmt.Errorf("unexpected entry %q", name+"/"+entry.Name())
		}
		worker.files = append(worker.files, entry.Name())
	}
	return worker, nil
}

// remove deletes every entry but the owner lock, a worker's transcripts before
// their directory.
func (d runDir) remove(root *os.Root) error {
	for _, entry := range d.entries {
		name := entry.Name()
		if name == runlog.OwnerLockName {
			continue
		}
		if worker, ok := d.workers[name]; ok {
			for _, file := range worker.files {
				if err := worker.root.Remove(file); err != nil {
					return err
				}
			}
		}
		if err := root.Remove(name); err != nil {
			return err
		}
	}
	return nil
}

func (d runDir) close() {
	for _, worker := range d.workers {
		worker.root.Close()
	}
}
