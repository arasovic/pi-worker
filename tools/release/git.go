package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// gitRedirects are the environment variables that point git at another
// repository.
var gitRedirects = []string{
	"GIT_DIR",
	"GIT_WORK_TREE",
	"GIT_INDEX_FILE",
	"GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES",
	"GIT_COMMON_DIR",
}

func (r releaser) runGit(ctx context.Context, root string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...)
	cmd.Env = sanitizedGitEnvironment(os.Environ())
	output, err := r.gitOutput(cmd)
	return strings.TrimSpace(string(output)), err
}

func sanitizedGitEnvironment(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		key, _, hasValue := strings.Cut(entry, "=")
		return hasValue && slices.Contains(gitRedirects, key)
	})
}

// ensureCleanWorktree checks that root is the top of its git worktree and that
// the worktree has no change and no untracked file.
func (r releaser) ensureCleanWorktree(ctx context.Context, root string) error {
	topLevel, err := r.runGit(ctx, root, "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("verify git repository root: %w", err)
	}
	same, err := sameDirectory(root, topLevel)
	if err != nil {
		return fmt.Errorf("verify git repository root: %w", err)
	}
	if !same {
		return fmt.Errorf("git repository root %q does not match discovered root %q", topLevel, root)
	}
	status, err := r.runGit(ctx, root, "status", "--short", "--untracked-files=all")
	if err != nil {
		return fmt.Errorf("check git worktree: %w", err)
	}
	if status != "" {
		return errors.New("working tree has uncommitted changes")
	}
	return nil
}

func (r releaser) ensureHead(ctx context.Context, root, commit string) error {
	head, err := r.runGit(ctx, root, "rev-parse", "HEAD")
	if err != nil {
		return fmt.Errorf("resolve git HEAD: %w", err)
	}
	if head != commit {
		return fmt.Errorf("release commit %q does not match repository HEAD %q", commit, head)
	}
	return nil
}

// sameDirectory compares the identity of two directories, so that a symlink or
// another case spelling of one directory passes. A path without a stat result
// is an error.
func sameDirectory(a, b string) (bool, error) {
	aInfo, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	bInfo, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(aInfo, bInfo), nil
}
