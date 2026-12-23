package run

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/pi"
)

// runGit executes one git command in dir and fails the test on any
// error, returning combined output.
func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
	}
	return string(output)
}

// isolateGitConfig keeps temporary-repository tests independent of the
// host user's git configuration and commit-signing setup.
func isolateGitConfig(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("HOME", t.TempDir())
}

// newGitRepo creates an isolated repository in a fresh temporary
// directory with one committed file and returns the directory.
func newGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	isolateGitConfig(t)
	runGit(t, dir, "init", "-q")
	runGit(t, dir, "config", "user.email", "test@pi-worker")
	runGit(t, dir, "config", "user.name", "pi-worker test")
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	runGit(t, dir, "add", "file.txt")
	runGit(t, dir, "commit", "-q", "-m", "initial")
	return dir
}

// mutate is a worker that edits the workspace and reports completion.
type mutate func(dir string) error

func (m mutate) Run(_ context.Context, req pi.WorkerRequest) pi.WorkerResult {
	if err := m(req.Workspace); err != nil {
		return pi.WorkerResult{Status: pi.StatusError, Error: err.Error()}
	}
	return pi.WorkerResult{Status: pi.StatusCompleted, Explanation: "ok"}
}

func declaredPaths(paths ...string) WriteDeclaration {
	return WriteDeclaration{Declared: true, Paths: paths}
}

// manualDeadlineContext is a test-only context whose deadline expiry the
// test triggers by hand: it embeds a live parent context, overrides Done
// to return the test's done channel, and overrides Err to report
// context.DeadlineExceeded once that channel is closed and nil before.
// aggregateStatus then deterministically sees the deadline exceeded at
// the exact moment the worker closes the channel.
type manualDeadlineContext struct {
	context.Context
	done chan struct{}
}

func (c *manualDeadlineContext) Done() <-chan struct{} {
	return c.done
}

func (c *manualDeadlineContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func TestControllerChangesMeasuredOnExpiredContext(t *testing.T) {
	// A run that finished its edit before the deadline is still the run
	// whose changes a caller most needs: the manifest must be measured
	// under a context independent of the expired parent, against the
	// before state recorded while the parent was still live. The test
	// synchronizes so the worker writes the file, closes the manual
	// deadline channel, and only then lets the run observe the expired
	// context.
	dir := newGitRepo(t)
	done := make(chan struct{})
	ctx := &manualDeadlineContext{Context: context.Background(), done: done}
	worker := mutate(func(dir string) error {
		if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("left behind\n"), 0o644); err != nil {
			return err
		}
		close(done)
		return nil
	})

	req := validRequest("a")
	req.Workspace = dir
	result, err := admittedRun(t, ctx, worker, req)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Status != contracts.RunTimedOut {
		t.Fatalf("status = %q, want timed-out", result.Status)
	}
	changes := result.Changes
	if changes == nil || changes.Omitted != "" || changes.TotalFiles != 1 {
		t.Fatalf("changes = %#v, want the mid-edit file measured on an expired run", changes)
	}
	if changes.Files[0].Path != "new.txt" || changes.Files[0].Status != "added" {
		t.Fatalf("file = %#v, want new.txt added", changes.Files[0])
	}
}

func TestControllerWritesCheckedOnTimedOutRun(t *testing.T) {
	// A run that stopped mid-edit is exactly the run whose stray writes
	// a caller most needs: the check runs on the terminal status with
	// the mid-edit file still in the workspace.
	dir := newGitRepo(t)
	done := make(chan struct{})
	ctx := &manualDeadlineContext{Context: context.Background(), done: done}
	worker := mutate(func(dir string) error {
		if err := os.WriteFile(filepath.Join(dir, "stray.txt"), []byte("left behind\n"), 0o644); err != nil {
			return err
		}

		close(done)
		return nil
	})

	req := validRequest("a")
	req.Workspace = dir
	req.Tasks[0].Writes = declaredPaths("declared.txt")
	result, err := admittedRun(t, ctx, worker, req)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Status != contracts.RunTimedOut {
		t.Fatalf("status = %q, want timed-out", result.Status)
	}
	writes := result.Writes
	if writes == nil {
		t.Fatalf("writes = nil, want a write check on a timed-out run")
	}
	if writes.Skipped != "" || writes.UndeclaredCount != 1 || len(writes.Undeclared) != 1 || writes.Undeclared[0] != "stray.txt" {
		t.Fatalf("writes = %#v, want exactly stray.txt undeclared", writes)
	}
}

func TestControllerRejectsPartialWriteDeclaration(t *testing.T) {
	// A partial write declaration is a usage error, not a state worth
	// running: the request is rejected before any worker starts, and
	// the error names the first task that declared nothing. The
	// writes-nothing declaration is how a task that will not write
	// takes part, so no expressible intent is lost to the rejection.
	dir := newGitRepo(t)
	req := validRequest("a", "b")
	req.Workspace = dir
	req.Tasks[0].Writes = declaredPaths("file.txt")
	_, err := admittedRun(t, context.Background(), mutate(func(dir string) error {
		return os.WriteFile(filepath.Join(dir, "file.txt"), []byte("changed\n"), 0o644)
	}), req)
	const want = "task 2 declared no writes while another task declared: the declaration is all-or-none; declare this task's paths, or declare the empty set if it writes nothing"
	if err == nil || err.Error() != want {
		t.Fatalf("run error = %v, want %q", err, want)
	}
	// No worker ran: file.txt still holds the four bytes newGitRepo
	// committed. That is independent evidence — a worker that ran
	// would have replaced them with "changed\n".
	got, err := os.ReadFile(filepath.Join(dir, "file.txt"))
	if err != nil {
		t.Fatalf("read file.txt: %v", err)
	}
	if string(got) != "one\n" {
		t.Fatalf("file.txt = %q, want %q: a worker must not have run", got, "one\n")
	}
}

func TestValidateWritePathAcceptedFormsNeverCleanToDotOrEscape(t *testing.T) {
	// The check relying on filepath.Clean of a declared path is safe
	// only because no value validateWritePath accepts can clean to "."
	// or to an escaping "..": the comparison would then compare
	// segments the declaration never meant. Assert the boundary rather
	// than reasoning about it.
	rejected := []string{
		"",            // empty
		"   ",         // whitespace-only
		"/etc/passwd", // absolute
		"../outside",  // escapes the workspace
		"a/../../outside",
		".",    // whole workspace
		"./",   // whole workspace via dot-slash
		"a/..", // cleans to the whole workspace
	}
	for _, value := range rejected {
		if _, err := validateWritePath(value); err == nil {
			t.Fatalf("validateWritePath accepted %q, want rejection", value)
		}
	}
	accepted := []string{
		"internal/run/",
		"./internal/run",
		"internal//run",
		"internal/./run",
		"src/../internal/run",
		".hidden",
		"internal/run/x.go",
	}
	for _, value := range accepted {
		clean, err := validateWritePath(value)
		if err != nil {
			t.Fatalf("validateWritePath rejected %q: %v", value, err)
		}
		if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			t.Fatalf("accepted path %q cleaned to %q, must be neither . nor an escaping ..", value, clean)
		}
	}
}
