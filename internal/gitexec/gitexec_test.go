package gitexec

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunFailure(t *testing.T) {
	dir := t.TempDir()
	if _, err := RunAt(context.Background(), dir, "init", "-q"); err != nil {
		t.Fatalf("git init: %v", err)
	}
	// An unborn branch prints "HEAD" and then fails.
	out, err := RunAt(context.Background(), dir, "rev-parse", "--abbrev-ref", "HEAD")
	var gitErr *Error
	if !errors.As(err, &gitErr) {
		t.Fatalf("err = %v, want *Error", err)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || gitErr.ExitCode != exitErr.ExitCode() || gitErr.ExitCode < 1 {
		t.Fatalf("ExitCode = %d, cause = %v, want a non-zero exit", gitErr.ExitCode, gitErr.Err)
	}
	if strings.TrimSpace(out) != "HEAD" || !strings.Contains(gitErr.Stderr, "\n") {
		t.Fatalf("stdout = %q, stderr = %q, want HEAD and several lines", out, gitErr.Stderr)
	}
	first, _, _ := strings.Cut(gitErr.Stderr, "\n")
	if want := "git rev-parse --abbrev-ref HEAD: exit status 128: " + first + "; "; !strings.HasPrefix(err.Error(), want) || strings.Contains(err.Error(), "\n") {
		t.Errorf("Error() = %q, want one line that starts with %q", err, want)
	}
}

func TestErrorKeepsTheEndOfALongStderr(t *testing.T) {
	const reason = "fatal: unable to read tree"
	err := &Error{Args: []string{"diff"}, Stderr: strings.Repeat("warning: a line per file\n", 1000) + reason + "\n", Err: errors.New("exit status 128")}
	if got := err.Error(); !strings.HasSuffix(got, "; "+reason) || len(got) > maxSaid+100 {
		t.Errorf("Error() has %d bytes and ends with %q, want at most %d and %q", len(got), got[len(got)-40:], maxSaid+100, reason)
	}
}

// Whether git was killed or never started, the context says why.
func TestAnEndedContextIsTheCause(t *testing.T) {
	dir := t.TempDir()
	if err := exec.Command("mkfifo", filepath.Join(dir, "pipe")).Run(); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	cause := errors.New("took too long")
	for name, limit := range map[string]time.Duration{"before git starts": 0, "while git runs": 200 * time.Millisecond} {
		ctx, cancel := context.WithTimeoutCause(context.Background(), limit, cause)
		defer cancel()
		// Nobody writes to the pipe, so git cannot finish.
		_, err := Run(ctx, dir, "hash-object", "pipe")
		var gitErr *Error
		if !errors.As(err, &gitErr) || gitErr.ExitCode != -1 || !errors.Is(err, cause) || err.Error() != "git hash-object pipe: took too long" {
			t.Errorf("%s: err = %v, want the cause and exit code -1", name, err)
		}
	}
}
