package gitchange

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// fileStamp identifies what was at a dirty path, so that a path the run never
// touched can be told from one it rewrote.
type fileStamp struct {
	absent  bool // a deletion is a dirty state too
	size    int64
	modTime time.Time
	exec    bool // the one mode bit git tracks
	// kind matters because a symlink and a regular file holding its target
	// text agree on everything else.
	kind os.FileMode
	// The content hash catches a rewrite that keeps size and restores the
	// modification time. Only regular files and symlinks have one.
	hashed      bool
	contentHash [sha256.Size]byte

	base entryKind // what the commit has there, the same in every snapshot

	dir       bool
	gitMarker bool // the directory has a .git entry
	// descendants are the untracked files in a directory that git tracks as
	// one path, a replaced file or a repository. They are sorted, and nil for
	// any other directory.
	descendants []string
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
	untracked, untrackedDirs, err := listUntracked(ctx, root)
	if err != nil {
		return nil, err
	}
	stamps := make(map[string]fileStamp, len(tracked)+len(untracked))
	for _, path := range untracked {
		if stamps[path], err = snapshotStamp(root, path); err != nil {
			return nil, err
		}
	}
	// Tracked paths come last, because a file that was removed from the index
	// and is still there is in both lists.
	for _, change := range tracked {
		stamp, err := snapshotStamp(root, change.path)
		if err != nil {
			return nil, err
		}
		stamp.base = change.from
		if stamp.dir && !untrackedDirs[change.path] {
			stamp.descendants = descendantsOf(change.path, untracked)
		}
		stamps[change.path] = stamp
	}
	return stamps, nil
}

// snapshotStamp stamps one path. A read failure is an error, because a path
// whose identity was not captured must not be dropped from the manifest later.
func snapshotStamp(root, path string) (fileStamp, error) {
	info, err := lstat(root, path)
	if os.IsNotExist(err) {
		return fileStamp{absent: true}, nil
	}
	if err != nil {
		return fileStamp{}, err
	}
	if info.IsDir() {
		marker, err := gitMarkerPresent(root, path)
		if err != nil {
			return fileStamp{}, err
		}
		return fileStamp{dir: true, kind: info.Mode().Type(), gitMarker: marker}, nil
	}
	stamp := fileStamp{size: info.Size(), modTime: info.ModTime(), exec: info.Mode()&0o111 != 0, kind: info.Mode().Type()}
	stamp.contentHash, stamp.hashed, err = hashPathContent(root, path, info)
	if err != nil {
		return fileStamp{}, err
	}
	return stamp, nil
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

// stampMatches reports whether a file is still what it was when stamped. It
// is not used for directory stamps.
func stampMatches(root, path string, stamp fileStamp) (bool, error) {
	info, err := lstat(root, path)
	if os.IsNotExist(err) {
		return stamp.absent, nil
	}
	if err != nil {
		return false, err
	}
	if stamp.absent || info.IsDir() || info.Mode().Type() != stamp.kind ||
		info.Size() != stamp.size || !info.ModTime().Equal(stamp.modTime) || (info.Mode()&0o111 != 0) != stamp.exec {
		return false, nil
	}
	if !stamp.hashed {
		return true, nil
	}
	hash, hashed, err := hashPathContent(root, path, info)
	return err == nil && hashed && hash == stamp.contentHash, err
}

// unchangedSince returns the dirty paths that are as they were before the run.
// Files are checked first because a directory depends on its files.
func unchangedSince(root string, dirty map[string]fileStamp, found listing) (map[string]bool, error) {
	unchanged := make(map[string]bool, len(dirty))
	for path, stamp := range dirty {
		if stamp.dir {
			continue
		}
		same, err := stampMatches(root, path, stamp)
		if err != nil {
			return nil, err
		}
		if same {
			unchanged[path] = true
		}
	}
	for path, stamp := range dirty {
		if !stamp.dir {
			continue
		}
		same, err := directoryUnchanged(root, path, stamp, found, unchanged)
		if err != nil {
			return nil, err
		}
		if same {
			unchanged[path] = true
		}
	}
	return unchanged, nil
}

// directoryUnchanged compares a directory stamp. Without recorded descendants
// being listed again is all there is to compare.
func directoryUnchanged(root, path string, stamp fileStamp, found listing, unchanged map[string]bool) (bool, error) {
	if stamp.descendants == nil {
		return found.untrackedDirs[path], nil
	}
	info, err := lstat(root, path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, nil
	}
	// The marker tells an empty directory from a nested repository.
	marker, err := gitMarkerPresent(root, path)
	if err != nil {
		return false, err
	}
	current := descendantsOf(path, found.untracked)
	if marker != stamp.gitMarker || !slices.Equal(current, stamp.descendants) {
		return false, nil
	}
	return !slices.ContainsFunc(current, func(file string) bool { return !unchanged[file] }), nil
}

// descendantsOf returns the sorted paths under dir, never nil.
func descendantsOf(dir string, paths []string) []string {
	under := []string{}
	for _, path := range paths {
		if strings.HasPrefix(path, dir+"/") {
			under = append(under, path)
		}
	}
	slices.Sort(under)
	return under
}

func fileStampEqual(a, b fileStamp) bool {
	return a.absent == b.absent && a.size == b.size && a.modTime.Equal(b.modTime) && a.exec == b.exec &&
		a.kind == b.kind && a.hashed == b.hashed && a.contentHash == b.contentHash &&
		a.dir == b.dir && a.gitMarker == b.gitMarker &&
		(a.descendants == nil) == (b.descendants == nil) && slices.Equal(a.descendants, b.descendants)
}

// movedPaths returns the sorted paths that appear in one snapshot only or
// differ between the two.
func movedPaths[S any](before, after map[string]S, equal func(a, b S) bool) []string {
	var moved []string
	for path, was := range before {
		if is, ok := after[path]; !ok || !equal(was, is) {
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
