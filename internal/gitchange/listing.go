package gitchange

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/arasovic/pi-worker/internal/gitexec"
)

// listing is what git reports about the workspace compared with a commit. All
// paths are relative to the repository root.
type listing struct {
	tracked       []FileChange         // line counts, no status yet
	base          map[string]entryKind // what the commit has at the tracked paths
	untracked     []string
	untrackedDirs map[string]bool // the untracked entries git listed as directories
}

func listWorkspace(ctx context.Context, root, base string) (listing, error) {
	changes, counts, err := diffBase(ctx, root, base, "--numstat")
	if err != nil {
		return listing{}, err
	}
	found := listing{base: make(map[string]entryKind, len(changes))}
	for _, change := range changes {
		found.base[change.path] = change.from
	}
	files, err := parseNumstatTracked(counts)
	if err != nil {
		return listing{}, err
	}
	for _, f := range files {
		if _, differs := found.base[f.Path]; differs {
			found.tracked = append(found.tracked, f)
		}
	}
	found.untracked, found.untrackedDirs, err = listUntracked(ctx, root)
	return found, err
}

// diffBase lists the tracked paths that differ from the commit base, followed
// by the output of format when one is given. Renames are not detected, so every
// path is literal. The files of a submodule and the commit it is on belong to
// another repository, so a path that was a submodule and still is one is left
// out.
func diffBase(ctx context.Context, root, base string, format ...string) (changes []rawChange, rest string, err error) {
	args := slices.Concat([]string{"diff", "--raw"}, format, []string{"--no-renames", "--ignore-submodules=dirty", "-z", base, "--"})
	out, err := gitexec.Run(ctx, root, args...)
	if err != nil {
		return nil, "", err
	}
	changes, rest, err = parseRaw(out)
	return slices.DeleteFunc(changes, func(change rawChange) bool {
		return change.from == entrySubmodule && change.to == entrySubmodule
	}), rest, err
}

// listUntracked returns the untracked paths that are not ignored. git marks a
// directory entry with a trailing slash, which is dropped so that one path is
// spelled one way. A nested repository listed as one entry fails the listing,
// because what changed inside it cannot be measured from here.
func listUntracked(ctx context.Context, root string) (paths []string, dirs map[string]bool, err error) {
	out, err := gitexec.Run(ctx, root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, nil, err
	}
	paths = nulSplit(out)
	if err := rejectCollapsedNestedRepositories(root, paths); err != nil {
		return nil, nil, err
	}
	dirs = map[string]bool{}
	for i, path := range paths {
		if trimmed, isDir := strings.CutSuffix(path, "/"); isDir {
			paths[i] = trimmed
			dirs[trimmed] = true
		}
	}
	return paths, dirs, nil
}

// rejectCollapsedNestedRepositories looks for a .git entry in each listed
// directory without entering it.
func rejectCollapsedNestedRepositories(root string, listed []string) error {
	for _, entry := range listed {
		path, isDir := strings.CutSuffix(entry, "/")
		if !isDir {
			continue
		}
		present, err := gitMarkerPresent(root, path)
		if err != nil {
			return err
		}
		if present {
			return fmt.Errorf("nested repository %q cannot be measured", path)
		}
	}
	return nil
}

// gitMarkerPresent reports whether path/.git exists.
func gitMarkerPresent(root, path string) (bool, error) {
	_, err := lstat(root, filepath.Join(path, ".git"))
	if os.IsNotExist(err) {
		return false, nil
	}
	return err == nil, err
}

// filePresent reports whether path is now something other than a directory.
func filePresent(root, path string) (bool, error) {
	info, err := lstat(root, path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !info.IsDir(), nil
}

// repoRoot fails rather than fall back to dir, which would report wrong paths.
func repoRoot(ctx context.Context, dir string) (string, error) {
	out, err := gitexec.Run(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// measureUntracked counts the lines of an untracked file the way git does, by
// comparing it with /dev/null.
func measureUntracked(ctx context.Context, root, path string) (FileChange, error) {
	info, err := lstat(root, path)
	if err != nil {
		return FileChange{}, err
	}
	if info.IsDir() {
		return FileChange{Path: path, Status: statusAdded, Directory: true}, nil
	}
	out, err := gitexec.Run(ctx, root, "diff", "--numstat", "--no-index", "-z", "--", "/dev/null", path)
	// Without a record, exit 1 is no answer. git could not read the path.
	if err != nil && (out == "" || !exitedOne(err)) {
		return FileChange{}, err
	}
	f, err := parseNumstatNoIndex(out)
	if err != nil {
		return FileChange{}, fmt.Errorf("git diff --no-index %s: %w", path, err)
	}
	if f.Path != path {
		return FileChange{}, fmt.Errorf("git diff --no-index %s: record names %q", path, f.Path)
	}
	f.Status = statusAdded
	return f, nil
}
