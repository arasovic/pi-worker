package history

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/arasovic/pi-worker/internal/runlog"
)

// pruneRunDirEntry reports whether name is one a run directory may
// hold: what the supervisor writes into it, and a snapshot replacement
// stage a killed supervisor can leave behind.
func pruneRunDirEntry(name string) bool {
	switch name {
	case runlog.RecordFileName, runlog.SnapshotFileName, runlog.DebugLogFileName, runlog.OwnerLockName:
		return true
	}
	return runlog.IsSnapshotTemp(name)
}

// openPruneWorkerDir opens one worker transcript directory of a run as
// its own root, checks it is the real directory the Lstat saw, and
// returns its transcripts' names. Anything in it but a regular *.jsonl
// file refuses it. The caller closes the root.
func openPruneWorkerDir(runRoot *os.Root, name string) (*os.Root, []string, error) {
	info, err := runRoot.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() {
		return nil, nil, fmt.Errorf("unexpected entry %q", name)
	}
	root, err := runRoot.OpenRoot(name)
	if err != nil {
		return nil, nil, err
	}
	if now, err := root.Stat("."); err != nil || !os.SameFile(now, info) {
		root.Close()
		return nil, nil, fmt.Errorf("%q is no longer the directory that was read", name)
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		root.Close()
		return nil, nil, err
	}
	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), runlog.TranscriptSuffix) {
			root.Close()
			return nil, nil, fmt.Errorf("unexpected entry %q", name+"/"+entry.Name())
		}
		files = append(files, entry.Name())
	}
	return root, files, nil
}

// removeRunDir deletes one run directory through its parent's root,
// after the same re-validation removeRunRecord does for a flat record,
// plus two questions only a directory raises. It never removes a tree
// wholesale: it deletes the entries it knows by name and then the
// empty directory, so anything it does not recognise stays.
//
//   - The name must still be a real directory — Lstat, so a symlink is
//     refused by what it is — and a run classified unknown at selection
//     whose directory changed within the grace window is spared as
//     unreadable, before identity is asked, exactly as removeRunRecord
//     spares a fresh unknown record.
//   - The directory is opened as its own root and checked to be the
//     directory the Lstat saw, so a name swapped for a symlink after
//     the Lstat is refused.
//   - When the directory has an owner lock, the lock is taken without
//     waiting and held through the deletes. A lock held by someone
//     else — a run that owns it now, or another prune deleting it — is
//     spared as running, before identity is asked: sparing destroys
//     nothing, so it may come first, as freshness does.
//   - The directory must be the one that was listed: the same file and
//     modification time as at selection. Size is not compared; a
//     directory's size says nothing about its content.
//   - Every entry must be a name the supervisor writes, or a snapshot
//     replacement stage, and a regular file or a symlink — or a
//     worker's transcript directory worker-<n>, a real directory, not
//     a symlink, opened as its own root and checked like the run
//     directory, holding only regular *.jsonl files. Its files are
//     deleted by name and then the empty directory. Anything else — a
//     notes file, another subdirectory, a symlink or a non-transcript
//     inside a worker directory — refuses the whole run directory
//     before a single entry, at either level, is removed.
//
// One ceiling is accepted by design: an entry can still appear between
// the scan and the final removal of the directory. Nothing then
// removes it; the directory's own removal fails because it is not
// empty, and that failure is reported like any other.
func removeRunDir(parent *os.Root, run runlog.Run, listed os.FileInfo) (spared string, err error) {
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
	if run.Outcome == "unknown" && time.Since(info.ModTime()) <= pruneGraceWindow {
		return "unreadable", nil
	}
	runRoot, err := parent.OpenRoot(name)
	if err != nil {
		return "", err
	}
	defer runRoot.Close()
	if now, err := runRoot.Stat("."); err != nil || !os.SameFile(now, info) {
		return "", fmt.Errorf("refusing to delete %q: no longer the run directory that was listed", run.Path)
	}

	var lock *os.File
	lockInfo, err := runRoot.Lstat(runlog.OwnerLockName)
	switch {
	case err == nil:
		if !lockInfo.Mode().IsRegular() {
			return "", fmt.Errorf("refusing to delete %q: its owner lock is not a regular file", run.Path)
		}
		lock, err = runRoot.OpenFile(runlog.OwnerLockName, os.O_RDONLY, 0)
		if err != nil {
			return "", err
		}
		defer lock.Close()
		held, err := runlog.TryLockOwner(lock)
		if err != nil {
			return "", fmt.Errorf("refusing to delete %q: %v", run.Path, err)
		}
		if !held {
			return "running", nil
		}
	case !errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("refusing to delete %q: cannot examine its owner lock: %v", run.Path, err)
	}
	if listed == nil || !os.SameFile(listed, info) || !listed.ModTime().Equal(info.ModTime()) {
		return "", fmt.Errorf("refusing to delete %q: no longer the run directory that was listed", run.Path)
	}

	entries, err := fs.ReadDir(runRoot.FS(), ".")
	if err != nil {
		return "", fmt.Errorf("refusing to delete %q: cannot be read: %v", run.Path, err)
	}
	type workerDir struct {
		root  *os.Root
		files []string
	}
	workers := make(map[string]workerDir)
	defer func() {
		for _, worker := range workers {
			worker.root.Close()
		}
	}()
	for _, entry := range entries {
		if _, isWorkerDir := runlog.ParseWorkerDirName(entry.Name()); isWorkerDir && entry.IsDir() {
			root, files, err := openPruneWorkerDir(runRoot, entry.Name())
			if err != nil {
				return "", fmt.Errorf("refusing to delete %q: %v", run.Path, err)
			}
			workers[entry.Name()] = workerDir{root, files}
			continue
		}
		if !pruneRunDirEntry(entry.Name()) || (!entry.Type().IsRegular() && entry.Type()&fs.ModeSymlink == 0) {
			return "", fmt.Errorf("refusing to delete %q: unexpected entry %q", run.Path, entry.Name())
		}
	}
	for _, entry := range entries {
		if entry.Name() == runlog.OwnerLockName {
			continue
		}
		if worker, ok := workers[entry.Name()]; ok {
			for _, file := range worker.files {
				if err := worker.root.Remove(file); err != nil {
					return "", err
				}
			}
		}
		if err := runRoot.Remove(entry.Name()); err != nil {
			return "", err
		}
	}
	if lock != nil {
		if err := runRoot.Remove(runlog.OwnerLockName); err != nil {
			return "", err
		}
		lock.Close()
	}
	return "", parent.Remove(name)
}
