package gitchange

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/arasovic/pi-worker/internal/gitexec"
)

// listing is what git reports about the workspace compared with a commit. All
// paths are relative to the repository root.
type listing struct {
	tracked       []FileChange    // line counts, no status yet
	inBase        map[string]bool // files of the commit
	untracked     []string
	untrackedDirs map[string]bool // the untracked entries git listed as directories
}

// listWorkspace ignores submodules: their content belongs to another
// repository. Renames are not detected, so every path is literal.
func listWorkspace(ctx context.Context, root, base string) (listing, error) {
	out, err := gitexec.Run(ctx, root, "diff", "--numstat", "--no-renames", "--ignore-submodules=all", "-z", base, "--")
	if err != nil {
		return listing{}, fmt.Errorf("git diff: %w", err)
	}
	found := listing{inBase: map[string]bool{}}
	if found.tracked, err = parseNumstatTracked(out); err != nil {
		return listing{}, err
	}
	tree, err := gitexec.Run(ctx, root, "ls-tree", "-r", "--name-only", "-z", base)
	if err != nil {
		return listing{}, fmt.Errorf("git ls-tree: %w", err)
	}
	for _, path := range nulSplit(tree) {
		found.inBase[path] = true
	}
	found.untracked, found.untrackedDirs, err = listUntracked(ctx, root)
	return found, err
}

// listUntracked returns the untracked paths that are not ignored. git marks a
// directory entry with a trailing slash, which is dropped so that one path is
// spelled one way. A nested repository listed as one entry fails the listing,
// because what changed inside it cannot be measured from here.
func listUntracked(ctx context.Context, root string) (paths []string, dirs map[string]bool, err error) {
	out, err := gitexec.Run(ctx, root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, nil, fmt.Errorf("git ls-files: %w", err)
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
			return fmt.Errorf("%s/.git: %w", path, err)
		}
		if present {
			return fmt.Errorf("nested repository %q cannot be measured", path)
		}
	}
	return nil
}

// gitMarkerPresent reports whether path/.git exists.
func gitMarkerPresent(root, path string) (bool, error) {
	_, err := os.Lstat(filepath.Join(root, path, ".git"))
	if os.IsNotExist(err) {
		return false, nil
	}
	return err == nil, err
}

// filePresent reports whether path is now something other than a directory.
func filePresent(root, path string) (bool, error) {
	info, err := os.Lstat(filepath.Join(root, path))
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
		return "", fmt.Errorf("git rev-parse --show-toplevel: %w", err)
	}
	return strings.TrimSpace(out), nil
}

// measureUntracked counts the lines of an untracked file the way git does, by
// comparing it with /dev/null.
func measureUntracked(ctx context.Context, root, path string) (FileChange, error) {
	info, err := os.Lstat(filepath.Join(root, path))
	if err != nil {
		return FileChange{}, fmt.Errorf("stat untracked path %s: %w", path, err)
	}
	if info.IsDir() {
		return FileChange{Path: path, Status: statusAdded, Directory: true}, nil
	}
	out, err := gitOutputAnyExit(ctx, root, "diff", "--numstat", "--no-index", "-z", "--", "/dev/null", path)
	if err != nil {
		return FileChange{}, fmt.Errorf("git diff --no-index %s: %w", path, err)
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

// gitOutputAnyExit returns the output also when git exits non-zero, which is
// how git diff --no-index reports a difference. A kill by the context looks
// the same and is not told apart.
func gitOutputAnyExit(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := gitexec.Run(ctx, dir, args...)
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return out, nil
	}
	return out, err
}
