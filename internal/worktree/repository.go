package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/arasovic/pi-worker/internal/gitexec"
)

// recordWait bounds the wait for another git to finish with the record of its
// worktree.
const recordWait = time.Second

// repository runs the git commands of this package. Tests put their own
// function in git.
type repository struct {
	git func(ctx context.Context, dir string, args ...string) (string, error)
}

func newRepository() repository {
	return repository{git: runGit}
}

// runGit runs one git command in dir and returns its stdout without the last
// line break. A path can end in a blank, which stays. dir alone says which
// repository is meant. git sets variables for a hook or an alias that name the
// checkout and the index it works on, and those must not change.
func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	for deadline := time.Now().Add(recordWait); ; time.Sleep(10 * time.Millisecond) {
		out, err := gitexec.RunAt(ctx, dir, args...)
		if err == nil {
			return strings.TrimSuffix(out, "\n"), nil
		}
		if !metHalfRecord(err) || time.Now().After(deadline) {
			return "", err
		}
	}
}

// metHalfRecord reports whether git stopped because another git is making or
// removing a worktree. Some commands read the records of all worktrees first,
// and in that one the file commondir is empty or gone for a moment. They have not
// changed anything then, so the command can run again.
func metHalfRecord(err error) bool {
	var failed *gitexec.Error
	return errors.As(err, &failed) && strings.Contains(failed.Stderr, "/commondir")
}

// errNoCommit is the error of head in a new repository, or on an orphan branch.
var errNoCommit = errors.New("the current branch has no commit yet")

// head returns the commit that is checked out in dir.
func (r repository) head(ctx context.Context, dir string) (string, error) {
	commit, err := r.git(ctx, dir, "rev-parse", "--verify", "--quiet", "HEAD")
	var failed *gitexec.Error
	if errors.As(err, &failed) && failed.ExitCode == 1 {
		return "", errNoCommit
	}
	return commit, err
}

// resolveMainRoot returns the root of the main worktree of the repository dir
// is in. Managed worktrees always live there. Using the caller's own top level
// would nest them inside a linked worktree (#191).
//
// A main checkout is where the git directory is the common directory. Its root
// is its top level, which also covers --separate-git-dir. A linked worktree
// takes the root from the common directory <root>/.git.
func (r repository) resolveMainRoot(ctx context.Context, dir string) (string, error) {
	gitDir, commonDir, err := r.gitDirs(ctx, dir)
	if err != nil {
		return "", err
	}
	root, isDotGit := strings.CutSuffix(commonDir, string(os.PathSeparator)+".git")
	if gitDir != commonDir && isDotGit {
		return root, nil
	}
	// A common directory that is not <root>/.git names no root. That is a
	// submodule (<superproject>/.git/modules/<name>) or a linked worktree of a
	// --separate-git-dir repository, which therefore resolves to itself.
	top, err := r.git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	// Behind a symlink the checkout has two spellings. Keep the caller's.
	if gitDir == commonDir && isDotGit && sameDir(root, statIfExists(top)) {
		return root, nil
	}
	return top, nil
}

// gitDirs returns the git directory of dir and the common one, both absolute.
func (r repository) gitDirs(ctx context.Context, dir string) (gitDir, commonDir string, err error) {
	var paths [2]string
	for i, flag := range [...]string{"--git-dir", "--git-common-dir"} {
		path, err := r.git(ctx, dir, "rev-parse", flag)
		if err != nil {
			return "", "", err
		}
		// git answers relative to the directory it ran in.
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		paths[i] = filepath.Clean(path)
	}
	return paths[0], paths[1], nil
}
