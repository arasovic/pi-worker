package gitexec

import (
	"context"
	"errors"
	"os"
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
	err := &Error{Args: []string{"diff"}, Stderr: strings.Repeat("warning: a line per file\n", 1000) + "\n\t" + reason + "\n", Err: errors.New("exit status 128")}
	if got := err.Error(); !strings.HasSuffix(got, " file; "+reason) || len(got) > maxSaid+100 {
		t.Errorf("Error() has %d bytes and ends with %q, want at most %d and %q", len(got), got[len(got)-40:], maxSaid+100, reason)
	}
}

// Whether git was cut off, never started or ended first, the context says why.
// While the filter hangs, it holds the pipes of git, and git holds the lock of
// the index.
func TestAnEndedContextIsTheCause(t *testing.T) {
	dir := t.TempDir()
	if _, err := RunAt(context.Background(), dir, "init", "-q"); err != nil {
		t.Fatalf("git init: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("* filter=slow\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cause := errors.New("took too long")
	for name, tc := range map[string]struct {
		limit  time.Duration
		filter string
	}{
		"before git starts":            {0, "sleep 10"},
		"while git runs":               {500 * time.Millisecond, "sleep 10"},
		"after a Ctrl-C has ended git": {500 * time.Millisecond, "kill -INT $PPID"},
	} {
		ctx, cancel := context.WithTimeoutCause(context.Background(), tc.limit, cause)
		defer cancel()
		started := time.Now()
		_, err := RunAt(ctx, dir, "-c", "filter.slow.clean="+tc.filter, "add", ".")
		var gitErr *Error
		if !errors.As(err, &gitErr) || gitErr.ExitCode != -1 || !errors.Is(err, cause) || err.Error() != "git -c filter.slow.clean="+tc.filter+" add .: took too long" {
			t.Errorf("%s: err = %v, want the cause and exit code -1", name, err)
		}
		if took := time.Since(started); took >= 10*time.Second {
			t.Errorf("%s: Run took %v, want it not to wait for the filter", name, took)
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git", "index.lock")); !os.IsNotExist(err) {
			t.Errorf("%s: index.lock: %v, want it removed", name, err)
		}
	}
}

func TestRunDoesNotWaitForAProgramThatGitLeft(t *testing.T) {
	started := time.Now()
	out, err := RunAt(context.Background(), t.TempDir(), "-c", "alias.leave=!sleep 10 & echo done", "leave")
	if took := time.Since(started); out != "done\n" || err != nil || took >= 10*time.Second {
		t.Errorf("Run = %q, %v after %v, want the output of git", out, err, took)
	}
}

func TestStatusDoesNotReplaceTheIndex(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(file, []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var index [3]os.FileInfo
	for i, args := range [][]string{{"init", "-q"}, {"add", "."}, {"status"}} {
		if _, err := RunAt(t.Context(), dir, args...); err != nil {
			t.Fatal(err)
		}
		index[i], _ = os.Stat(filepath.Join(dir, ".git", "index"))
		// The next command finds another time than the last one did.
		if err := os.Chtimes(file, time.Time{}, time.Unix(int64(i), 0)); err != nil {
			t.Fatal(err)
		}
	}
	if !os.SameFile(index[1], index[2]) {
		t.Error("git status replaced the index, and it held the lock for that")
	}
}
