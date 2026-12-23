package worktree

import (
	"context"
	"fmt"
	"maps"
	"slices"
)

// Entry describes one managed worktree, the checkout at
// <root>/.pi-worker/worktrees/<name> on branch run/<name>.
type Entry struct {
	Name   string
	Path   string
	Branch string
	Dirty  bool
	Merged bool
}

// List returns the managed worktrees sorted by name. Merged is judged against
// the HEAD of cwd. Nothing is changed.
func List(ctx context.Context, cwd string) ([]Entry, error) {
	return newRepository().list(ctx, cwd)
}

func (r repository) list(ctx context.Context, cwd string) ([]Entry, error) {
	root, err := r.resolveMainRoot(ctx, cwd)
	if err != nil {
		return nil, fmt.Errorf("resolve repository root: %w", err)
	}
	head, err := r.git(ctx, cwd, "rev-parse", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("resolve caller HEAD: %w", err)
	}
	checkouts, err := r.checkouts(ctx, root)
	if err != nil {
		return nil, err
	}
	merged, err := r.branches(ctx, root, "list merged run branches", "--merged="+head)
	if err != nil {
		return nil, err
	}

	entries := make([]Entry, 0, len(checkouts))
	for _, name := range slices.Sorted(maps.Keys(checkouts)) {
		ref := checkouts[name]
		dirty, err := r.checkoutHasChanges(ctx, ref.path)
		if err != nil {
			return nil, fmt.Errorf("inspect worktree %q: %w", ref.path, err)
		}
		_, isMerged := merged[name]
		entries = append(entries, Entry{Name: name, Path: ref.path, Branch: ref.branch, Dirty: dirty, Merged: isMerged})
	}
	return entries, nil
}

// checkouts returns the managed checkouts by name. Each must have its branch,
// and each managed branch its checkout.
func (r repository) checkouts(ctx context.Context, root string) (map[string]entryRef, error) {
	output, err := r.git(ctx, root, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, fmt.Errorf("list worktrees: %w", err)
	}
	checkouts, err := parseManagedWorktreeList(root, output)
	if err != nil {
		return nil, err
	}
	branches, err := r.branches(ctx, root, "list run branches")
	if err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(checkouts)) {
		if _, ok := branches[name]; !ok {
			return nil, fmt.Errorf("managed checkout %q is missing branch %q", checkouts[name].path, checkouts[name].branch)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(branches)) {
		if _, ok := checkouts[name]; !ok {
			return nil, fmt.Errorf("managed branch %q is missing its checkout", BranchFor(name))
		}
	}
	return checkouts, nil
}

// branches returns the names of the managed branches that filters select.
func (r repository) branches(ctx context.Context, root, step string, filters ...string) (map[string]struct{}, error) {
	args := append([]string{"for-each-ref"}, filters...)
	output, err := r.git(ctx, root, append(args, "--format=%(refname)", "refs/heads")...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", step, err)
	}
	return parseManagedBranchNames(output)
}

func (r repository) checkoutHasChanges(ctx context.Context, path string) (bool, error) {
	out, err := r.git(ctx, path, "-c", "status.showUntrackedFiles=all", "status", "--porcelain=v1")
	if err != nil {
		return false, err
	}
	return out != "", nil
}
