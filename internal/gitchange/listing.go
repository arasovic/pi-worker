package gitchange

import (
	"context"
	"errors"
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
	tracked   []FileChange         // line counts, no status yet
	changes   map[string]rawChange // the same paths
	untracked []string
}

func listWorkspace(ctx context.Context, root, base string) (listing, error) {
	changes, counts, err := diffBase(ctx, root, base, "--numstat")
	if err != nil {
		return listing{}, err
	}
	found := listing{changes: make(map[string]rawChange, len(changes))}
	for _, change := range changes {
		found.changes[change.path] = change
	}
	files, err := parseNumstatTracked(counts)
	if err != nil {
		return listing{}, err
	}
	for _, f := range files {
		// The counts also have the submodules that diffBase leaves out.
		if _, differs := found.changes[f.Path]; differs {
			found.tracked = append(found.tracked, f)
		}
	}
	found.untracked, err = listUntracked(ctx, root)
	return found, err
}

// closely makes git compare every file with care, whatever the user or a worker
// configured. Otherwise a changed permission, a rewrite that kept size and time,
// a link that became a file with the same text, or anything that a file system
// monitor missed can be no change for git.
var closely = []string{
	"-c", "core.fileMode=true",
	"-c", "core.trustctime=true", "-c", "core.checkStat=default",
	"-c", "core.symlinks=true",
	"-c", "core.fsmonitor=false",
}

// diffBase lists the tracked paths that differ from the commit base, followed
// by the output of format when one is given. Renames are not detected, so every
// path is literal. The files of a submodule and the commit it is on belong to
// another repository, so a path that was a submodule and still is one is left
// out.
func diffBase(ctx context.Context, root, base string, format ...string) (changes []rawChange, rest string, err error) {
	args := slices.Concat(closely, []string{"diff", "--raw"}, format, []string{"--no-renames", "--ignore-submodules=dirty", "-z", base, "--"})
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
func listUntracked(ctx context.Context, root string) ([]string, error) {
	out, err := gitexec.Run(ctx, root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	paths := nulSplit(out)
	if err := rejectCollapsedNestedRepositories(root, paths); err != nil {
		return nil, err
	}
	for i, path := range paths {
		paths[i] = strings.TrimSuffix(path, "/")
	}
	return paths, nil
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
	return strings.TrimSuffix(out, "\n"), nil // a path can end in a blank
}

// requireRoot fails when root is no longer the root of a work tree, which has an
// empty prefix. git would answer for other files, such as those of a repository
// around root.
func requireRoot(ctx context.Context, root string) error {
	out, err := gitexec.Run(ctx, root, "rev-parse", "--is-inside-work-tree", "--show-prefix")
	if err == nil && out != "true\n\n" {
		err = fmt.Errorf("%q is no longer the root of a git work tree", root)
	}
	return err
}

// measureUntracked counts the lines of an untracked file the way git does, by
// comparing it with /dev/null. That command follows a link to a directory or to
// a named pipe, so a link is counted here. Its content is its target.
func measureUntracked(ctx context.Context, root, path string) (FileChange, error) {
	info, err := lstat(root, path)
	if err != nil {
		return FileChange{}, err
	}
	switch {
	case info.IsDir():
		return FileChange{Path: path, Status: statusAdded, Directory: true}, nil
	case info.Mode()&os.ModeSymlink != 0:
		target, err := readLink(root, path)
		return FileChange{Path: path, Status: statusAdded, Added: len(slices.Collect(strings.Lines(target)))}, err
	}
	operand := path
	if path == "-" {
		operand = "./-" // a plain dash is the standard input
	}
	out, err := gitexec.Run(ctx, root, "diff", "--numstat", "--no-index", "-z", "--", "/dev/null", operand)
	// Without a record, exit 1 is no answer. git could not read the path.
	if err != nil && (out == "" || !exitedOne(err)) {
		return FileChange{}, err
	}
	f, err := parseNumstatNoIndex(out)
	if err != nil {
		return FileChange{}, fmt.Errorf("git diff --no-index %s: %w", path, err)
	}
	if f.Path != operand {
		return FileChange{}, fmt.Errorf("git diff --no-index %s: record names %q", path, f.Path)
	}
	f.Path, f.Status = path, statusAdded
	return f, nil
}

// exitedOne reports whether git exited 1. That is an answer from git config
// for an unset key, and from git diff --no-index for a difference.
func exitedOne(err error) bool {
	var gitErr *gitexec.Error
	return errors.As(err, &gitErr) && gitErr.ExitCode == 1
}
