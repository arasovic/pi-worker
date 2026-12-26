package worktree

import (
	"context"
	"fmt"

	"github.com/arasovic/pi-worker/internal/gitexec"
)

// Remove removes the checkout and branch expected describes, only if they are
// clean, merged and unchanged since the caller listed them. It never forces.
func Remove(ctx context.Context, cwd string, expected Entry) error {
	return newRepository().remove(ctx, cwd, expected)
}

func (r repository) remove(ctx context.Context, cwd string, expected Entry) error {
	if err := ValidateRemove(expected); err != nil {
		return err
	}
	fresh, err := r.find(ctx, cwd, expected.Name)
	if err != nil {
		return err
	}
	if !samePath(fresh.Path, expected.Path) || fresh.Branch != expected.Branch || fresh.Dirty != expected.Dirty || fresh.Merged != expected.Merged {
		return errChanged(expected.Name)
	}
	if err := ValidateRemove(fresh); err != nil {
		return err
	}
	return r.removeCheckout(ctx, cwd, fresh, "branch", "-d", fresh.Branch)
}

// ValidateRemove checks what must hold before anything is removed.
func ValidateRemove(wt Entry) error {
	if !ValidName(wt.Name) {
		return fmt.Errorf("invalid worktree name %q", wt.Name)
	}
	if wt.Dirty {
		return fmt.Errorf("refuse to remove worktree %q: checkout is dirty", wt.Name)
	}
	if !wt.Merged {
		return fmt.Errorf("refuse to remove worktree %q: branch %q is not merged", wt.Name, wt.Branch)
	}
	return nil
}

// find lists the worktrees again, right before a removal, and returns name's.
func (r repository) find(ctx context.Context, cwd, name string) (Entry, error) {
	entries, err := r.list(ctx, cwd)
	if err != nil {
		return Entry{}, fmt.Errorf("list worktrees: %w", err)
	}
	for _, entry := range entries {
		if entry.Name == name {
			return entry, nil
		}
	}
	return Entry{}, fmt.Errorf("worktree %q not found: retry", name)
}

func errChanged(name string) error {
	return fmt.Errorf("worktree %q changed: retry", name)
}

// removeCheckout removes the checkout, then its branch with deleteBranch. When
// the branch cannot be deleted it tries once to put the checkout back.
func (r repository) removeCheckout(ctx context.Context, dir string, entry Entry, deleteBranch ...string) error {
	if _, err := r.git(ctx, dir, "worktree", "remove", entry.Path); err != nil {
		return fmt.Errorf("remove worktree %q: %w", entry.Path, err)
	}
	_, deleteErr := r.git(ctx, dir, deleteBranch...)
	if deleteErr == nil {
		return nil
	}
	restoreCtx, cancel := gitexec.UninterruptedContext(ctx, finishWait)
	defer cancel()
	if _, err := r.git(restoreCtx, dir, "worktree", "add", entry.Path, entry.Branch); err != nil {
		return fmt.Errorf("delete branch %q: %w; restore checkout %q from branch %q failed: %v", entry.Branch, deleteErr, entry.Path, entry.Branch, err)
	}
	return fmt.Errorf("delete branch %q: %w; checkout %q restored from branch %q", entry.Branch, deleteErr, entry.Path, entry.Branch)
}
