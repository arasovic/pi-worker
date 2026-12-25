package gitchange

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"
)

// fileStamp identifies what was at a dirty path, so that a path the run never
// touched can be told from one it rewrote.
type fileStamp struct {
	absent  bool // a deletion is a dirty state too
	size    int64
	modTime int64 // in nanoseconds, so that == compares it
	exec    bool  // the one mode bit git tracks
	// kind matters because a symlink and a regular file holding its target
	// text agree on everything else.
	kind os.FileMode
	// The content hash catches a rewrite that keeps size and restores the
	// modification time. Only regular files and symlinks have one.
	hashed      bool
	contentHash [sha256.Size]byte

	// git has no entry for a directory unless it is a repository. Any other
	// directory counts as absent, and the files in it are paths of their own.
	repository bool // git has the directory as one entry
	gitMarker  bool // the directory has a .git

	base entryKind // what the commit has there, the same in every snapshot
}

// snapshotDirtyStamps stamps every path that differs from the commit base or
// is untracked. The base stays the one the run started from, so a commit made
// during the run does not drop paths from the set.
func snapshotDirtyStamps(ctx context.Context, dir, base string) (map[string]fileStamp, error) {
	root, err := repoRoot(ctx, dir)
	if err != nil {
		return nil, err
	}
	tracked, _, err := diffBase(ctx, root, base)
	if err != nil {
		return nil, err
	}
	untracked, err := listUntracked(ctx, root)
	if err != nil {
		return nil, err
	}
	stamps := make(map[string]fileStamp, len(tracked)+len(untracked))
	for _, path := range untracked {
		if stamps[path], err = snapshotStamp(root, rawChange{path: path}); err != nil {
			return nil, err
		}
	}
	// Tracked paths come last, because a file that was removed from the index
	// and is still there is in both lists.
	for _, change := range tracked {
		if stamps[change.path], err = snapshotStamp(root, change); err != nil {
			return nil, err
		}
	}
	return stamps, nil
}

// snapshotStamp stamps the path of a change. A read failure is an error,
// because a path whose identity was not captured must not be dropped from the
// manifest later.
func snapshotStamp(root string, change rawChange) (fileStamp, error) {
	stamp := fileStamp{base: change.from}
	info, err := lstat(root, change.path)
	if os.IsNotExist(err) {
		stamp.absent = true
		return stamp, nil
	}
	if err != nil {
		return stamp, err
	}
	if info.IsDir() {
		stamp.repository = change.to == entrySubmodule
		stamp.gitMarker, err = gitMarkerPresent(root, change.path)
		stamp.absent = !stamp.repository && !stamp.gitMarker
		return stamp, err
	}
	stamp.kind, stamp.exec = info.Mode().Type(), info.Mode()&0o111 != 0
	stamp.size, stamp.modTime = info.Size(), info.ModTime().UnixNano()
	stamp.contentHash, stamp.hashed, err = hashPathContent(root, change.path, info)
	return stamp, err
}

// lstat describes path without following it. A path below a file is missing
// too, although the system has another error for it.
func lstat(root, path string) (os.FileInfo, error) {
	info, err := os.Lstat(filepath.Join(root, path))
	if errors.Is(err, syscall.ENOTDIR) {
		err = &os.PathError{Op: "lstat", Path: path, Err: os.ErrNotExist}
	}
	return info, pathError(path, err)
}

// pathError names the file of an os error the way the manifest does, relative
// to the repository root.
func pathError(path string, err error) error {
	var failed *os.PathError
	if errors.As(err, &failed) {
		return &os.PathError{Op: failed.Op, Path: path, Err: failed.Err}
	}
	return err
}

// hashPathContent hashes what git would compare, which is the streamed bytes of
// a regular file or the unfollowed target of a symlink. hashed is false for any
// other kind of entry.
func hashPathContent(root, path string, info os.FileInfo) (hash [sha256.Size]byte, hashed bool, err error) {
	full := filepath.Join(root, path)
	switch {
	case info.Mode().IsRegular():
		file, err := os.Open(full)
		if err != nil {
			return hash, false, pathError(path, err)
		}
		defer file.Close()
		digest := sha256.New()
		if _, err := io.Copy(digest, file); err != nil {
			return hash, false, pathError(path, err)
		}
		return [sha256.Size]byte(digest.Sum(nil)), true, nil
	case info.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(full)
		if err != nil {
			return hash, false, pathError(path, err)
		}
		return sha256.Sum256([]byte(target)), true, nil
	default:
		return hash, false, nil
	}
}

// unchangedSince returns the dirty paths that are as they were before the run.
func unchangedSince(root string, dirty map[string]fileStamp, found listing) (map[string]bool, error) {
	unchanged := make(map[string]bool, len(dirty))
	for path, was := range dirty {
		change, differs := found.changes[path]
		if !differs { // git has there what the commit has
			change = rawChange{path, was.base, was.base}
		}
		is, err := snapshotStamp(root, change)
		if err != nil {
			return nil, err
		}
		unchanged[path] = was == is
	}
	return unchanged, nil
}

// movedPaths returns the sorted paths that appear in one snapshot only or
// differ between the two.
func movedPaths[S comparable](before, after map[string]S) []string {
	var moved []string
	for path, was := range before {
		if is, ok := after[path]; !ok || was != is {
			moved = append(moved, path)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			moved = append(moved, path)
		}
	}
	slices.Sort(moved)
	return moved
}
