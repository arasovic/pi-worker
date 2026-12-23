package gitexec

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

func TestRunFailureKeepsStdoutAndCause(t *testing.T) {
	dir := t.TempDir()
	if _, err := Run(context.Background(), dir, "init", "-q"); err != nil {
		t.Fatalf("git init: %v", err)
	}
	// An unborn branch prints "HEAD" and then fails.
	out, err := Run(context.Background(), dir, "rev-parse", "--abbrev-ref", "HEAD")
	var gitErr *Error
	if !errors.As(err, &gitErr) {
		t.Fatalf("err = %v, want *Error", err)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || gitErr.ExitCode != exitErr.ExitCode() || gitErr.ExitCode < 1 {
		t.Fatalf("ExitCode = %d, cause = %v, want a non-zero exit", gitErr.ExitCode, gitErr.Err)
	}
	if strings.TrimSpace(out) != "HEAD" || gitErr.Stderr == "" {
		t.Fatalf("stdout = %q, stderr = %q, want HEAD and a message", out, gitErr.Stderr)
	}
	if got := strings.Join(gitErr.Args, " "); got != "rev-parse --abbrev-ref HEAD" {
		t.Fatalf("Args = %q", got)
	}
	if err.Error() != gitErr.Err.Error() {
		t.Fatalf("Error() = %q, want the cause text %q", err.Error(), gitErr.Err.Error())
	}
}

func TestRunStartFailureHasNoExitCode(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Run(ctx, t.TempDir(), "version")
	var gitErr *Error
	if !errors.As(err, &gitErr) || gitErr.ExitCode != -1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %#v, want an *Error with exit code -1 that wraps context.Canceled", err)
	}
}
