package worktree

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Bounds on the git output that is parsed.
const (
	maxListed   = 4096
	maxLineSize = 64 * 1024
)

// entryRef is where one managed checkout is and what it has checked out.
type entryRef struct {
	path   string
	branch string
}

// listedWorktree is one block of git worktree list --porcelain.
type listedWorktree struct {
	path, branch           string
	hasPath, hasBranch     bool
	bare, locked, prunable bool
}

// add takes one line of the block.
func (w *listedWorktree) add(line string) error {
	switch {
	case strings.HasPrefix(line, "worktree "):
		if w.hasPath {
			return fmt.Errorf("malformed git worktree output: duplicate worktree line %q", line)
		}
		w.hasPath, w.path = true, strings.TrimPrefix(line, "worktree ")
	case strings.HasPrefix(line, "branch "):
		if w.hasBranch {
			return fmt.Errorf("malformed git worktree output: duplicate branch line %q", line)
		}
		w.hasBranch, w.branch = true, strings.TrimPrefix(line, "branch ")
	case strings.HasPrefix(line, "HEAD "), line == "detached":
		// A managed checkout that is detached fails for its missing branch.
	case line == "bare":
		w.bare = true
	case strings.HasPrefix(line, "locked"):
		w.locked = true
	case strings.HasPrefix(line, "prunable"):
		w.prunable = true
	default:
		return fmt.Errorf("malformed git worktree output: unexpected line %q", line)
	}
	return nil
}

// checkManaged refuses a managed checkout that is not usable as name.
func (w listedWorktree) checkManaged(name string) error {
	want := "refs/heads/" + BranchFor(name)
	switch {
	case !w.hasBranch:
		return fmt.Errorf("managed checkout %q is missing its branch", w.path)
	case w.bare:
		return fmt.Errorf("managed checkout %q is bare", w.path)
	case w.prunable:
		return fmt.Errorf("managed checkout %q is prunable", w.path)
	case w.locked:
		return fmt.Errorf("managed checkout %q is locked", w.path)
	case w.branch != want:
		return fmt.Errorf("managed checkout %q points to %q, want %q", w.path, w.branch, want)
	}
	return nil
}

// eachListedWorktree calls visit for every block of output, in order.
func eachListedWorktree(output string, visit func(listedWorktree) error) error {
	var block listedWorktree
	count := 0
	end := func() error {
		done := block
		block = listedWorktree{}
		if !done.hasPath {
			if done.hasBranch {
				return fmt.Errorf("malformed git worktree output: entry missing worktree path")
			}
			return nil
		}
		if count++; count > maxListed {
			return fmt.Errorf("malformed git worktree output: too many entries")
		}
		return visit(done)
	}

	scanner := newLineScanner(output)
	for scanner.Scan() {
		var err error
		if line := scanner.Text(); line == "" {
			err = end()
		} else {
			err = block.add(line)
		}
		if err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("parse git worktree output: %w", err)
	}
	return end()
}

// parseManagedWorktreeList returns the managed checkouts in the porcelain
// output, by name. Other worktrees are ignored.
func parseManagedWorktreeList(root, output string) (map[string]entryRef, error) {
	dir := managedDir(root)
	dirInfo := statIfExists(dir)
	entries := make(map[string]entryRef)
	err := eachListedWorktree(output, func(listed listedWorktree) error {
		name, managed, err := managedNameFromPath(dir, dirInfo, listed.path)
		if err != nil || !managed {
			return err
		}
		if err := listed.checkManaged(name); err != nil {
			return err
		}
		if _, dup := entries[name]; dup {
			return fmt.Errorf("duplicate managed checkout %q", listed.path)
		}
		entries[name] = entryRef{path: listed.path, branch: BranchFor(name)}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

// parseManagedBranchNames returns the managed names among full ref names, one
// per line.
func parseManagedBranchNames(output string) (map[string]struct{}, error) {
	names := make(map[string]struct{})
	scanner := newLineScanner(output)
	count := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if count++; count > maxListed {
			return nil, fmt.Errorf("malformed git ref output: too many entries")
		}
		name, managed := strings.CutPrefix(line, "refs/heads/"+branchPrefix)
		if !managed {
			continue
		}
		if !ValidName(name) {
			return nil, fmt.Errorf("managed branch %q has invalid name %q", line, name)
		}
		if _, dup := names[name]; dup {
			return nil, fmt.Errorf("duplicate managed branch %q", line)
		}
		names[name] = struct{}{}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("parse git ref output: %w", err)
	}
	return names, nil
}

func newLineScanner(output string) *bufio.Scanner {
	scanner := bufio.NewScanner(strings.NewReader(output))
	scanner.Buffer(make([]byte, 0, 4096), maxLineSize)
	return scanner
}

// managedNameFromPath returns the name of the checkout at path when it is a
// direct child of dir. dirInfo is nil when dir does not exist.
func managedNameFromPath(dir string, dirInfo os.FileInfo, path string) (name string, managed bool, err error) {
	if !filepath.IsAbs(path) {
		return "", false, fmt.Errorf("malformed git worktree output: path %q is not absolute", path)
	}
	if filepath.Clean(path) != path {
		return "", false, fmt.Errorf("malformed git worktree output: path %q is not clean", path)
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return "", false, fmt.Errorf("malformed git worktree output: path %q: %w", path, err)
	}
	if rel == "." {
		return "", false, fmt.Errorf("managed checkout path %q is missing a name", path)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		// Spellings can differ on a case-insensitive filesystem, where git
		// reports the one it recorded. The directory identity decides.
		if dirInfo == nil || !sameDir(filepath.Dir(path), dirInfo) {
			return "", false, nil
		}
		rel = filepath.Base(path)
	}
	if strings.ContainsRune(rel, os.PathSeparator) {
		return "", false, fmt.Errorf("managed checkout path %q is nested; want <root>/.pi-worker/worktrees/<name>", path)
	}
	if !ValidName(rel) {
		return "", false, fmt.Errorf("managed checkout path %q has invalid name %q", path, rel)
	}
	return rel, true, nil
}
