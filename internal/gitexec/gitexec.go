// Package gitexec runs the git commands of a run and of its worktree. It passes
// argv directly to git, with no shell. It also knows the environment variables
// that choose a repository for git.
package gitexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// Error is a git command that did not start or did not exit zero.
type Error struct {
	Args []string
	// ExitCode is -1 when git did not exit with a status: it did not start, or
	// a signal ended it.
	ExitCode int
	Stderr   string
	// Err is the error from os/exec, or the cause of a context that ended.
	Err error
}

// maxSaid bounds the stderr in an error text. git can warn about every file
// before it says why it failed.
const maxSaid = 1 << 10

// waitDelay is how long git has to end after its context did. It is also how
// long the output of git is read after git ended, because a program that git
// started, such as a hook, can run on and hold it open.
const waitDelay = time.Second

// lineBreaks also takes the blank lines and the indentation of a hint.
var lineBreaks = regexp.MustCompile(`\n\s*`)

// Error states the command, how it ended and what git said, on one line.
func (e *Error) Error() string {
	text := fmt.Sprintf("git %s: %v", strings.Join(e.Args, " "), e.Err)
	if said := strings.TrimSpace(e.Stderr); said != "" {
		said = said[max(0, len(said)-maxSaid):]
		text += ": " + lineBreaks.ReplaceAllString(said, "; ")
	}
	return text
}

func (e *Error) Unwrap() error { return e.Err }

// Run runs git with args in dir and returns its stdout. git finds its repository
// as it does for the user, so GIT_DIR comes before dir. A failure is an *Error.
// The stdout is returned on failure too, because some git commands print a
// meaningful answer and then exit non-zero.
func Run(ctx context.Context, dir string, args ...string) (string, error) {
	// Only "git config" reads GIT_CONFIG. Its answer would be about another file
	// than the ones git goes by.
	return run(ctx, dir, []string{"GIT_CONFIG"}, args)
}

// RunAt is Run for the repository that dir is in, whatever repository the
// environment names.
func RunAt(ctx context.Context, dir string, args ...string) (string, error) {
	return run(ctx, dir, repositoryVariables, args)
}

// run runs git without the environment variables in unset.
func run(ctx context.Context, dir string, unset, args []string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	// "git status" would hold the lock of the index while it works, to store new
	// file times there, and other git commands in the workspace fail in that time.
	// "git diff" does not go by this setting. It takes the lock only when it found
	// a file with a new time and the same content.
	cmd.Env = append(without(cmd.Environ(), unset), "GIT_OPTIONAL_LOCKS=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if isUninterrupted(ctx) {
		leaveTerminalGroup(cmd)
	}
	// A killed git leaves its lock files behind, and the next git command of the
	// user fails on them.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = waitDelay
	err := cmd.Run()
	// ErrWaitDelay means that git exited zero, and that a program it started
	// still holds its output.
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		return stdout.String(), nil
	}
	if endedBySignal(err) && ctx.Err() == nil {
		if isUninterrupted(ctx) {
			// git had not left the group of the terminal yet, so it has not done
			// anything.
			return run(ctx, dir, unset, args)
		}
		// A Ctrl-C goes to git too, and git can end before ctx does.
		select {
		case <-ctx.Done():
		case <-time.After(waitDelay):
		}
	}
	if ctx.Err() != nil {
		// The status of a git that was cut off does not say why, and on Windows
		// it is 1, which some commands use as an answer.
		return stdout.String(), &Error{Args: args, ExitCode: -1, Err: context.Cause(ctx)}
	}
	exitCode := -1
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		exitCode = exitErr.ExitCode()
	}
	return stdout.String(), &Error{Args: args, ExitCode: exitCode, Stderr: stderr.String(), Err: err}
}

func endedBySignal(err error) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == -1
}
