package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/arasovic/pi-worker/internal/gitexec"
)

// repository runs the git commands of this package. Tests put their own
// function in git.
type repository struct {
	git func(ctx context.Context, dir string, args ...string) (string, error)
}

func newRepository() repository {
	return repository{git: runGit}
}

// runGit runs one git command in dir and returns its trimmed stdout. A failure
// states the command and git's stderr.
func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := gitexec.Run(ctx, dir, args...)
	var gitErr *gitexec.Error
	if errors.As(err, &gitErr) {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(gitErr.Stderr))
	}
	return strings.TrimSpace(out), nil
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
