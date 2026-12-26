package worktree

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/arasovic/pi-worker/internal/gitexec"
)

// Remove removes the checkout and branch expected describes, only if they are
// clean, merged and unchanged since the caller listed them, and cwd is outside
// of the checkout.
func Remove(ctx context.Context, cwd string, expected Entry) error {
	return newRepository().remove(ctx, cwd, expected)
}

func (r repository) remove(ctx context.Context, cwd string, expected Entry) error {
	if err := ValidateRemove(cwd, expected); err != nil {
		return err
	}
	fresh, err := r.find(ctx, cwd, expected.Name)
	if err != nil {
		return err
	}
	if fresh != expected {
		return errChanged(expected.Name)
	}
	return r.removeCheckout(ctx, cwd, fresh, func() error { return r.deleteMerged(ctx, cwd, fresh.Branch) })
}

// deleteMerged deletes branch only if it is merged into the HEAD of dir. git
// branch -d would ask the upstream of the branch instead, if it has one.
func (r repository) deleteMerged(ctx context.Context, dir, branch string) error {
	merged, err := r.mergedBranches(ctx, dir)
	if err != nil {
		return err
	}
	if !slices.Contains(merged, branch) {
		return errors.New("it is not merged any more")
	}
	_, err = r.git(ctx, dir, "branch", "-D", branch)
	return err
}

// ValidateRemove checks what must hold before a command that runs in cwd removes
// anything.
func ValidateRemove(cwd string, wt Entry) error {
	if !ValidName(wt.Name) {
		return fmt.Errorf("invalid worktree name %q", wt.Name)
	}
	if wt.Problem != "" {
		return fmt.Errorf("refuse to remove worktree %q: %s", wt.Name, wt.Problem)
	}
	// In there the branch is the caller's own HEAD, so Merged says nothing.
	if wt.Holds(cwd) {
		return fmt.Errorf("refuse to remove worktree %q: the current directory is in it", wt.Name)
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
func (r repository) removeCheckout(ctx context.Context, dir string, entry Entry, deleteBranch func() error) error {
	if err := r.deleteCheckout(ctx, dir, entry.Path); err != nil {
		return fmt.Errorf("remove worktree %q: %w", entry.Path, err)
	}
	deleteErr := deleteBranch()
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

// deleteCheckout deletes a clean checkout. git refuses one that has submodules.
// It wants --force for them and then checks nothing, so that is done here.
func (r repository) deleteCheckout(ctx context.Context, dir, path string) error {
	_, refusal := r.git(ctx, dir, "worktree", "remove", path)
	if refusal == nil {
		return nil
	}
	if dirty, err := r.checkoutHasChanges(ctx, path); err != nil || dirty {
		return refusal
	}
	if atRisk, err := r.submoduleAtRisk(ctx, path); err != nil || atRisk != "" {
		return refusal
	}
	_, err := r.git(ctx, dir, "worktree", "remove", "--force", path)
	return err
}
