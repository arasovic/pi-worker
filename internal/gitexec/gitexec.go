// Package gitexec runs the git commands of a run and of its worktree. It passes
// argv directly to git, with no shell.
package gitexec

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
)

// Error is a git command that did not start or did not exit zero. Its text is
// the text of Err, so each caller adds its own prefix and stderr.
type Error struct {
	Args []string
	// ExitCode is -1 when git did not exit with a status: it did not start, or
	// a signal ended it.
	ExitCode int
	Stderr   string
	// Err is the error from os/exec.
	Err error
}

func (e *Error) Error() string { return e.Err.Error() }

func (e *Error) Unwrap() error { return e.Err }

// Run runs git with args in dir and returns its stdout. A failure is an *Error.
// The stdout is returned on failure too, because some git commands print a
// meaningful answer and then exit non-zero.
//
// A context that ends while git runs kills it. Err is then an *exec.ExitError,
// not the context error.
func Run(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.String(), nil
	}
	exitCode := -1
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		exitCode = exitErr.ExitCode()
	}
	return stdout.String(), &Error{Args: args, ExitCode: exitCode, Stderr: stderr.String(), Err: err}
}
