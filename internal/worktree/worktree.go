// Package worktree creates, lists and removes private git worktrees for runs.
package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Prepared describes a freshly created worktree.
type Prepared struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Branch string `json:"branch"`
	Head   string `json:"head"`
}

// refusal is a Prepare problem the caller must fix.
type refusal struct {
	msg string
}

func (e *refusal) Error() string { return e.msg }

// IsRefusal reports whether err is a Prepare refusal the caller must fix, as
// opposed to an ended context or an internal error.
func IsRefusal(err error) bool {
	var r *refusal
	return errors.As(err, &r)
}

// ValidName reports whether name is 1 to 64 lowercase letters, digits and
// hyphens, starting and ending with a letter or digit.
func ValidName(name string) bool {
	if len(name) < 1 || len(name) > 64 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '-' && i > 0 && i < len(name)-1:
		default:
			return false
		}
	}
	return true
}

// branchPrefix starts the branch of every managed worktree.
const branchPrefix = "run/"

// BranchFor returns the branch of the managed worktree name.
func BranchFor(name string) string {
	return branchPrefix + name
}

// managedDir holds the managed worktrees of the repository whose main worktree
// is root.
func managedDir(root string) string {
	return filepath.Join(root, ".pi-worker", "worktrees")
}

// Prepare creates the worktree <root>/.pi-worker/worktrees/<name> on branch
// run/<name> from the HEAD of cwd, which differs from the main worktree's HEAD
// when cwd is a linked worktree. An existing path or branch is refused before
// anything changes. When git fails or ctx ends, the checkout and the branch are
// removed again.
func Prepare(ctx context.Context, cwd, name string) (Prepared, error) {
	return newRepository().prepare(ctx, cwd, name)
}

func (r repository) prepare(ctx context.Context, cwd, name string) (Prepared, error) {
	if !ValidName(name) {
		return Prepared{}, &refusal{msg: fmt.Sprintf("invalid worktree name %q: use 1 to 64 characters of lowercase letters, digits and hyphens, starting and ending with a letter or digit", name)}
	}
	root, err := r.resolveMainRoot(ctx, cwd)
	if err != nil {
		return Prepared{}, endedOr(ctx, "resolve repository root", &refusal{msg: fmt.Sprintf("--worktree requires the current directory to be inside a git work tree: %v", err)})
	}
	prepared := Prepared{Name: name, Path: filepath.Join(managedDir(root), name), Branch: BranchFor(name)}
	if err := r.requireUnused(ctx, root, prepared); err != nil {
		return Prepared{}, err
	}
	prepared.Head, err = r.git(ctx, cwd, "rev-parse", "HEAD")
	if err != nil {
		return Prepared{}, endedOr(ctx, "resolve HEAD", &refusal{msg: fmt.Sprintf("resolve HEAD: %v", err)})
	}
	if err := ignoreManaged(root); err != nil {
		return Prepared{}, &refusal{msg: fmt.Sprintf("create worktree %s: %v", prepared.Path, err)}
	}
	if err := r.claim(ctx, root, prepared); err != nil {
		return Prepared{}, err
	}
	// git has the last word, and its refusal is ours too.
	if _, err := r.git(ctx, root, "worktree", "add", prepared.Path, prepared.Branch); err != nil {
		step := "create worktree " + prepared.Path
		err = endedOr(ctx, step, &refusal{msg: fmt.Sprintf("%s: %v", step, err)})
		if left := r.discard(ctx, root, prepared); left != nil {
			err = fmt.Errorf("%w; remove the unfinished worktree: %v", err, left)
		}
		return Prepared{}, err
	}
	return prepared, nil
}

// requireUnused refuses a worktree whose directory or branch exists.
func (r repository) requireUnused(ctx context.Context, root string, wanted Prepared) error {
	if _, err := os.Lstat(wanted.Path); err == nil {
		return exists("worktree " + wanted.Path)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("create worktree %s: %v", wanted.Path, err)
	}
	if _, err := r.git(ctx, root, "rev-parse", "--verify", "--quiet", "refs/heads/"+wanted.Branch); err == nil {
		return exists("branch " + wanted.Branch)
	}
	// The command also fails for a branch that does not exist, which is fine.
	return endedOr(ctx, "create worktree "+wanted.Path, nil)
}

// exists refuses a name because of what an earlier run left under it.
func exists(what string) error {
	return &refusal{msg: what + " already exists; collect it or choose another name"}
}

// ignoreManaged makes git in the main checkout ignore the managed worktrees.
// Otherwise each one is a nested repository there, which no run can measure and
// which "git add -A" takes in. The file is ours, unlike a .gitignore in the root.
func ignoreManaged(root string) error {
	dir := managedDir(root)
	file := filepath.Join(dir, ".gitignore")
	if _, err := os.Lstat(file); err == nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, []byte("*\n"), 0o644)
}

// endedOr returns the error of an ended ctx, which explains a failed step
// better than anything else, and otherwise when ctx is still live.
func endedOr(ctx context.Context, step string, otherwise error) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%s: %w", step, err)
	}
	return otherwise
}
