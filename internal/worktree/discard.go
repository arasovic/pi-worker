package worktree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/arasovic/pi-worker/internal/gitexec"
)

// finishWait bounds the steps that are finished after the context of the caller
// is over.
const finishWait = 10 * time.Second

// claim makes the branch of a new worktree. Of two starts with one name only one
// can make it, so whatever is found under the name later is its own and may be
// discarded. A git that was cut off would leave open who made it.
func (r repository) claim(ctx context.Context, root string, wanted Prepared) error {
	uninterrupted, cancel := gitexec.UninterruptedContext(ctx, finishWait)
	defer cancel()
	if _, err := r.git(uninterrupted, root, "branch", wanted.Branch, wanted.Head); err != nil {
		step := "create branch " + wanted.Branch
		return endedOr(ctx, step, &refusal{msg: fmt.Sprintf("%s: %v", step, err)})
	}
	return nil
}

// discard removes what there is under a claimed name. A "git worktree add" that
// fails or is ended leaves its checkout when it was already running a hook.
func (r repository) discard(ctx context.Context, root string, claimed Prepared) error {
	ctx, cancel := gitexec.UninterruptedContext(ctx, finishWait)
	defer cancel()
	// Under another name the files hold up nothing, however long it takes to
	// delete them and even when that fails.
	trash := fmt.Sprintf("%s.discarded-%d", claimed.Path, os.Getpid())
	if _, err := os.Lstat(claimed.Path); err == nil {
		if err := os.Rename(claimed.Path, trash); err != nil {
			return err
		}
	}
	forgetErr := r.forgetCheckout(ctx, root, claimed)
	// No other start gets this name while the branch exists, so the record went
	// first.
	branchErr := r.deleteBranch(ctx, root, claimed)
	return errors.Join(forgetErr, branchErr, removeDir(trash))
}

// forgetCheckout removes git's record of the claimed checkout, if it has one.
// When a user has moved a checkout by hand, a record that matches only the path
// or only the branch can be about that checkout.
func (r repository) forgetCheckout(ctx context.Context, root string, claimed Prepared) error {
	found, err := r.checkouts(ctx, root)
	if err != nil {
		return err
	}
	for _, c := range found {
		if c.name == claimed.Name && c.branch == claimed.Branch {
			// The second --force is for the lock that git holds while it is at work.
			_, err := r.git(ctx, root, "worktree", "remove", "--force", "--force", c.path)
			return err
		}
	}
	return nil
}

// deleteBranch deletes the claimed branch unless a hook has made a commit on it.
func (r repository) deleteBranch(ctx context.Context, root string, claimed Prepared) error {
	ref := "refs/heads/" + claimed.Branch
	// A git that is ended while it makes a lock file leaves that file behind.
	lock, err := r.git(ctx, root, "rev-parse", "--git-path", ref+".lock")
	if err != nil {
		return err
	}
	if !filepath.IsAbs(lock) {
		lock = filepath.Join(root, lock)
	}
	os.Remove(lock) // git names a lock that stays
	_, err = r.git(ctx, root, "update-ref", "-d", ref, claimed.Head)
	return err
}

// removeDir removes a directory that a program may still write to. A child of
// git, or a hook, can go on for a moment after git was ended.
func removeDir(path string) error {
	deadline := time.Now().Add(finishWait)
	err := os.RemoveAll(path)
	// RemoveAll fails with fs.ErrExist when a new file has come in meanwhile.
	for errors.Is(err, fs.ErrExist) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		err = os.RemoveAll(path)
	}
	return err
}
