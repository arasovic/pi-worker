package gitchange

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
)

// fileStamp identifies what was at a dirty path, so that a path the run left
// alone can be told from one it changed. It holds what git tracks and no more.
// With the modification time, writing the same bytes again would be a change.
type fileStamp struct {
	absent bool              // a deletion is a dirty state too
	mode   os.FileMode       // only what git tracks of it
	hash   [sha256.Size]byte // see hashPathContent

	// git has no entry for a directory unless it is a repository. Any other
	// directory counts as absent, and the files in it are paths of their own.
	repository bool // git has the directory as one entry
	gitMarker  bool // the directory has a .git

	base entryKind // what the commit has there, the same in every snapshot
}

// snapshotDirtyStamps stamps every path that differs from the commit base or
// is untracked, and the marked ones, which can differ without a word from git.
// The base stays the one the run started from, so a commit made during the run
// does not drop paths from the set.
func snapshotDirtyStamps(ctx context.Context, root, base string, marked []rawChange) (map[string]fileStamp, error) {
	tracked, _, err := diffBase(ctx, root, base)
	if err != nil {
		return nil, err
	}
	untracked, err := listUntracked(ctx, root)
	if err != nil {
		return nil, err
	}
	stamps := make(map[string]fileStamp, len(tracked)+len(untracked)+len(marked))
	for _, path := range untracked {
		if stamps[path], err = snapshotStamp(root, rawChange{path: path}); err != nil {
			return nil, err
		}
	}
	// Tracked paths come last, because a file that was removed from the index
	// and is still there is in both lists. A marked file is in the diff too when
	// its index entry differs, and only the diff knows what the commit has there.
	for _, change := range slices.Concat(marked, tracked) {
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
	// Of all permissions, git tracks only whether the owner can execute a file.
	stamp.mode = info.Mode() & (os.ModeType | 0o100)
	stamp.hash, err = hashPathContent(root, change.path, info)
	return stamp, err
}

// lstat describes path without following any link in it. Below a file or a link
// there is nothing for git, so such a path is missing.
func lstat(root, path string) (os.FileInfo, error) {
	for dir := filepath.Dir(path); dir != "."; dir = filepath.Dir(dir) {
		if info, err := os.Lstat(filepath.Join(root, dir)); err == nil && !info.IsDir() {
			return nil, &os.PathError{Op: "lstat", Path: path, Err: os.ErrNotExist}
		}
	}
	info, err := os.Lstat(filepath.Join(root, path))
	return info, pathError(path, err)
}

// readLink returns the target of a link, which is its content for git.
func readLink(root, path string) (string, error) {
	target, err := os.Readlink(filepath.Join(root, path))
	return target, pathError(path, err)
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
// a regular file or the unfollowed target of a symlink. The hash of any other
// kind of entry is zero.
func hashPathContent(root, path string, info os.FileInfo) (hash [sha256.Size]byte, err error) {
	switch {
	case info.Mode().IsRegular():
		file, err := os.Open(filepath.Join(root, path))
		if err != nil {
			return hash, pathError(path, err)
		}
		defer file.Close()
		digest := sha256.New()
		if _, err := io.Copy(digest, file); err != nil {
			return hash, pathError(path, err)
		}
		return [sha256.Size]byte(digest.Sum(nil)), nil
	case info.Mode()&os.ModeSymlink != 0:
		target, err := readLink(root, path)
		return sha256.Sum256([]byte(target)), err
	default:
		return hash, nil
	}
}

// unchangedSince returns the dirty paths that are as they were before the run.
func unchangedSince(root string, dirty map[string]fileStamp, found listing) (map[string]bool, error) {
	unchanged := make(map[string]bool, len(dirty))
	for path, was := range dirty {
		change, differs := found.changes[path]
		if !differs { // git sees there what the commit has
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
