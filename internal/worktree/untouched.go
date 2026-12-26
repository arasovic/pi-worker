package worktree

import (
	"context"
	"fmt"
	"path/filepath"
)

// RemoveUntouched removes a worktree that Prepare made and that nothing has
// written to. The caller must know that no worker started. It can only check
// that the checkout is clean and that checkout and branch are still at the
// prepared HEAD. Whether the branch is merged is not asked, because the
// caller's HEAD may have moved since.
func RemoveUntouched(ctx context.Context, cwd string, expected Prepared) error {
	return newRepository().removeUntouched(ctx, cwd, expected)
}

func (r repository) removeUntouched(ctx context.Context, cwd string, expected Prepared) error {
	if !ValidName(expected.Name) {
		return fmt.Errorf("invalid worktree name %q", expected.Name)
	}
	root, err := r.resolveMainRoot(ctx, cwd)
	if err != nil {
		return endedOr(ctx, "resolve repository root", fmt.Errorf("resolve repository root: %v", err))
	}
	if err := checkPrepared(root, expected); err != nil {
		return err
	}

	// A listing would run git status in every other worktree too.
	dirty, err := r.checkoutHasChanges(ctx, expected.Path)
	if err != nil {
		return err
	}
	if dirty {
		return fmt.Errorf("refuse to remove worktree %q: checkout is dirty", expected.Name)
	}
	if err := r.requireHead(ctx, "checkout", expected, expected.Path, "rev-parse", "HEAD"); err != nil {
		return err
	}
	ref := "refs/heads/" + expected.Branch
	if err := r.requireHead(ctx, "branch", expected, root, "rev-parse", "--verify", "--quiet", ref); err != nil {
		return err
	}
	checkout := Entry{Name: expected.Name, Path: expected.Path, Branch: expected.Branch}
	return r.removeCheckout(ctx, root, checkout, func(ctx context.Context) error {
		// update-ref compares and deletes in one step, so a branch another process
		// moves in the meantime survives.
		_, err := r.git(ctx, root, "update-ref", "-d", ref, expected.Head)
		return err
	})
}

// checkPrepared requires expected to be what Prepare would have made in root.
func checkPrepared(root string, expected Prepared) error {
	path := filepath.Join(managedDir(root), expected.Name)
	if !samePath(expected.Path, path) {
		return fmt.Errorf("expected path %q does not match computed %q", expected.Path, path)
	}
	if branch := BranchFor(expected.Name); expected.Branch != branch {
		return fmt.Errorf("expected branch %q does not match computed %q", expected.Branch, branch)
	}
	if expected.Head == "" {
		return fmt.Errorf("expected head is empty for worktree %q", expected.Name)
	}
	return nil
}

// requireHead refuses unless the git command in dir still answers the prepared
// HEAD.
func (r repository) requireHead(ctx context.Context, what string, expected Prepared, dir string, args ...string) error {
	head, err := r.git(ctx, dir, args...)
	if err != nil {
		return endedOr(ctx, "resolve "+what+" HEAD", errChanged(expected.Name))
	}
	if head != expected.Head {
		return errChanged(expected.Name)
	}
	return nil
}
