package gitchange

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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

// gitCommit stages and commits every change in dir, the way a run that
// commits its own work does; the change manifest must still report the
// files because its base is the before-state HEAD, not the current one.
func gitCommit(t *testing.T, dir string) {
	t.Helper()
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-q", "-m", "work")
}

// edit is what one task does to the workspace. Tasks are numbered from 1.
type edit func(task int, dir string) error

// mutate is an edit that is the same for every task.
func mutate(change func(dir string) error) edit {
	return func(_ int, dir string) error { return change(dir) }
}

// byTask is an edit that differs per task. A task with no entry writes nothing.
func byTask(changes map[int]func(dir string) error) edit {
	return func(task int, dir string) error {
		if change := changes[task]; change != nil {
			return change(dir)
		}
		return nil
	}
}

var idle = mutate(func(string) error { return nil })

// measure captures dir, lets every task edit and settle in turn, and reports.
func measure(t *testing.T, ctx context.Context, dir string, claims [][]string, tasks int, work edit) Report {
	t.Helper()
	baseline := Capture(ctx, dir, claims)
	for task := range tasks {
		if err := work(task+1, dir); err != nil {
			t.Fatalf("task %d: %v", task+1, err)
		}
		if err := baseline.Settle(task); err != nil {
			t.Fatalf("settle: %v", err)
		}
	}
	compared, err := baseline.Compare()
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	return compared.Report()
}

func runWithChanges(t *testing.T, work edit, dir string) Report {
	t.Helper()
	return measure(t, context.Background(), dir, nil, 1, work)
}

func runWithWrites(t *testing.T, work edit, dir string, tasks []string, claims [][]string) Report {
	t.Helper()
	return measure(t, context.Background(), dir, claims, len(tasks), work)
}

func declaredPaths(paths ...string) []string {
	return append([]string{}, paths...)
}
