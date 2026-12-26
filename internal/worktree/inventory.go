package worktree

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// Entry describes one managed worktree, the checkout at
// <root>/.pi-worker/worktrees/<name> on branch run/<name>.
type Entry struct {
	Name   string
	Path   string
	Branch string
	Dirty  bool
	Merged bool
	// Problem says why the checkout cannot be judged, for example because git is
	// still making it. Dirty and Merged mean something only without it.
	Problem string
}

// Holds reports whether path, which is absolute, is in the checkout.
func (e Entry) Holds(path string) bool {
	checkout := statIfExists(e.Path)
	// The parent of a symlink is not the parent of the directory it leads to.
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	for !sameDir(path, checkout) {
		parent := filepath.Dir(path)
		if parent == path {
			return false
		}
		path = parent
	}
	return true
}

// List returns the managed worktrees sorted by name. Merged is judged against
// the HEAD of cwd. Each worktree is judged by itself, so a broken one does not
// get in the way of the others. Nothing is changed.
func List(ctx context.Context, cwd string) ([]Entry, error) {
	return newRepository().list(ctx, cwd)
}

func (r repository) list(ctx context.Context, cwd string) ([]Entry, error) {
	root, err := r.resolveMainRoot(ctx, cwd)
	if err != nil {
		return nil, fmt.Errorf("resolve repository root: %w", err)
	}
	found, err := r.checkouts(ctx, root)
	if err != nil {
		return nil, err
	}
	merged, err := r.mergedBranches(ctx, cwd)
	if err != nil {
		return nil, err
	}

	entries := make([]Entry, 0, len(found))
	for _, c := range found {
		entry := Entry{Name: c.name, Path: c.path, Branch: BranchFor(c.name), Problem: c.problem()}
		if entry.Problem == "" {
			entry.Merged = slices.Contains(merged, entry.Branch)
			if entry.Dirty, err = r.checkoutHasChanges(ctx, c.path); err != nil {
				entry.Problem = err.Error()
			}
		}
		entries = append(entries, entry)
	}
	if ctx.Err() != nil {
		return nil, context.Cause(ctx) // which is no problem of a worktree
	}
	slices.SortFunc(entries, func(a, b Entry) int { return cmp.Compare(a.Name, b.Name) })
	return entries, nil
}

// mergedBranches returns the run branches that are merged into the HEAD of dir.
func (r repository) mergedBranches(ctx context.Context, dir string) ([]string, error) {
	head, err := r.head(ctx, dir)
	if errors.Is(err, errNoCommit) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("resolve caller HEAD: %w", err)
	}
	merged, err := r.git(ctx, dir, "for-each-ref", "--merged="+head, "--format=%(refname:lstrip=2)", "refs/heads/"+branchPrefix)
	return strings.Fields(merged), err
}

// listedCheckout is a managed checkout as git lists it.
type listedCheckout struct {
	name, path string
	branch     string // empty when none is checked out
	// state is git's own line about a checkout that it holds a lock on or cannot
	// find, such as "locked initializing" for one that it is making.
	state string
}

// problem says why this is not a finished checkout on its own branch, or
// returns "".
func (c listedCheckout) problem() string {
	switch {
	case c.state != "":
		return fmt.Sprintf("git says %q", c.state)
	case c.branch == "":
		return "it is on no branch"
	case c.branch != BranchFor(c.name):
		return fmt.Sprintf("it is on branch %q", c.branch)
	}
	return ""
}

// checkouts returns the managed checkouts of the main worktree root and leaves
// out every other worktree. A run branch without a checkout is no sign of a
// broken one. Its checkout can belong to another main worktree of a
// --separate-git-dir repository.
func (r repository) checkouts(ctx context.Context, root string) ([]listedCheckout, error) {
	output, err := r.git(ctx, root, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var listed []listedCheckout
	for line := range strings.Lines(output) {
		line = strings.TrimSuffix(line, "\n")
		label, value, _ := strings.Cut(line, " ")
		if label == "worktree" {
			listed = append(listed, listedCheckout{name: filepath.Base(value), path: value})
		}
		if len(listed) == 0 {
			continue
		}
		switch last := &listed[len(listed)-1]; label {
		case "branch":
			last.branch = strings.TrimPrefix(value, "refs/heads/")
		case "locked", "prunable":
			last.state = line
		}
	}
	dir := managedDir(root)
	return slices.DeleteFunc(listed, func(c listedCheckout) bool {
		// The checkout can be gone, so only its parent is compared by identity.
		return !ValidName(c.name) || !samePath(filepath.Dir(c.path), dir)
	}), nil
}

func (r repository) checkoutHasChanges(ctx context.Context, path string) (bool, error) {
	out, err := r.git(ctx, path, "-c", "status.showUntrackedFiles=all", "status", "--porcelain=v1")
	if err != nil {
		return false, err
	}
	return out != "", nil
}
