package gitchange

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestOmissionReasons(t *testing.T) {
	t.Parallel()
	ended, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
	t.Cleanup(cancel)
	corruptIndex := func(t *testing.T, dir string) { write(t, dir, ".git/index", "not an index") }

	for _, test := range []struct {
		name   string
		ctx    context.Context
		before func(t *testing.T, dir string)
		work   func(t *testing.T, dir string)
		reason string
		cause  string
	}{
		{name: "outside a work tree", reason: reasonWorkTreeUnconfirmed, cause: "fatal: not a git repository",
			before: func(t *testing.T, dir string) { remove(t, dir, ".git") }},
		{name: "bare repository", reason: reasonWorkTreeUnconfirmed, cause: "in a bare repository",
			before: func(t *testing.T, dir string) { git(t, dir, "config", "core.bare", "true") }},
		{name: "context already done", ctx: ended, reason: reasonContextDone},
		{name: "workspace removed by the run", reason: reasonMeasurementFail, cause: ": no such file or directory",
			work: func(t *testing.T, dir string) { remove(t, dir, ".") }},
		{name: "another work tree set by the run", reason: reasonMeasurementFail, cause: "is no longer the root of a git work tree",
			work: func(t *testing.T, dir string) {
				other := filepath.Join(t.TempDir(), "other")
				git(t, dir, "worktree", "add", other)
				git(t, dir, "config", "core.worktree", other)
			}},
		{name: "first inspection failed", reason: reasonMeasurementFail, before: corruptIndex, cause: "status --porcelain: exit status 128: ",
			work: func(t *testing.T, dir string) { remove(t, dir, ".git/index") }},
		{name: "second inspection failed", reason: reasonMeasurementFail, cause: "git ls-files -v -s -z --: exit status 128: ",
			work: func(t *testing.T, dir string) {
				write(t, dir, "file.txt", "stashed\n")
				git(t, dir, "stash", "push", "-q")
				corruptIndex(t, dir)
			}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			dir := newRepo(t)
			if test.before != nil {
				test.before(t, dir)
			}
			ctx := test.ctx
			if ctx == nil {
				ctx = context.Background()
			}
			baseline := Capture(ctx, dir, [][]string{{"a"}})
			if test.work != nil {
				test.work(t, dir)
			}

			report := baseline.Report()

			wantOmitted(t, report, test.reason, test.cause)
			if report.Git != nil {
				t.Errorf("git = %+v, want none", report.Git)
			}
		})
	}
}

// The state is still compared, also when the run removed the directory it
// started in.
func TestFirstCommitOfARepository(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	git(t, dir, "checkout", "-q", "--orphan", "unborn")
	write(t, dir, "sub/a.txt", "a\n")

	report := measure(t, filepath.Join(dir, "sub"), [][]string{{}}, func() {
		remove(t, dir, "sub")
		commitAll(t, dir)
	})

	wantOmitted(t, report, reasonUnbornHead, "")
	if report.Git == nil || report.Git.Before.Head != "" || report.Git.After.Head != git(t, dir, "rev-parse", "HEAD") {
		t.Errorf("git = %+v, want the first commit", report.Git)
	}
}

// The repository around the worktree does not list the file of the first task,
// which must not count as a change that the second task made to it.
func TestLinkedWorktreeWithoutItsGitFile(t *testing.T) {
	t.Parallel()
	repo := newRepo(t)
	write(t, repo, ".gitignore", "wt\n")
	commitAll(t, repo)
	git(t, repo, "worktree", "add", "wt")
	dir := filepath.Join(repo, "wt")

	report := measure(t, dir, [][]string{{"file.txt"}, {}},
		func() { write(t, dir, "file.txt", "two\n") },
		func() { remove(t, dir, ".git") })

	wantOmitted(t, report, reasonMeasurementFail, "is no longer the root of a git work tree")
	if report.Git != nil {
		t.Errorf("git = %+v, want none", report.Git)
	}
}

// useFakeGit links testdata/fake-git as the only or the first git on PATH.
func useFakeGit(t *testing.T, path string) {
	t.Helper()
	script, err := filepath.Abs("testdata/fake-git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	symlink(t, bin, "git", script)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
}

// failGit makes the nth git command containing match fail.
func failGit(t *testing.T, match string, nth int) (failed func() bool) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	count := filepath.Join(t.TempDir(), "count")
	t.Setenv("FAKE_GIT_REAL", real)
	t.Setenv("FAKE_GIT_MATCH", match)
	t.Setenv("FAKE_GIT_NTH", strconv.Itoa(nth))
	t.Setenv("FAKE_GIT_COUNT", count)
	useFakeGit(t, os.Getenv("PATH"))
	return func() bool {
		ran, err := os.ReadFile(count)
		return err == nil && bytes.Count(ran, []byte("\n")) >= nth
	}
}

// One failed command omits the whole manifest, even when later ones succeed,
// and accuses nobody. Stamps are taken after each of the two tasks and at the
// end. git diff --no-index also exits 1 when it cannot read the file.
func TestAFailedGitCommandOmitsTheManifest(t *testing.T) {
	for _, test := range []struct {
		name    string
		command string
		nth     int
		status  string
	}{
		{"state at capture", "stash list", 1, "2"},
		{"trust at capture", "config --path --get core.excludesFile", 1, "2"},
		{"stamp at capture", "diff --raw --no-renames", 1, "2"},
		{"stamp after a task", "diff --raw --no-renames", 2, "2"},
		{"stamp at the end", "diff --raw --no-renames", 4, "2"},
		{"root at the end", "--is-inside-work-tree --show-prefix", 5, "2"},
		{"listing at the end", "diff --raw --numstat", 1, "2"},
		{"new file at the end", "diff --numstat --no-index", 1, "1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := newRepo(t)
			failed := failGit(t, test.command, test.nth)
			t.Setenv("FAKE_GIT_STATUS", test.status)

			report := measure(t, dir, [][]string{{"new.txt"}, {}},
				func() { write(t, dir, "new.txt", "new\n") }, func() {})

			if !failed() {
				t.Fatalf("git ran %q fewer than %d times", test.command, test.nth)
			}
			wantOmitted(t, report, reasonMeasurementFail, test.command)
		})
	}
}

func TestCaptureIsBoundedByItsOwnLimit(t *testing.T) {
	t.Setenv("FAKE_GIT_HANG", "1")
	useFakeGit(t, "")

	started := time.Now()
	baseline := capture(context.Background(), t.TempDir(), nil, 50*time.Millisecond)

	if elapsed := time.Since(started); elapsed > 30*time.Second {
		t.Errorf("capture took %v, want it cut off by its limit", elapsed)
	}
	if baseline.before != nil {
		t.Errorf("before = %+v, want none", baseline.before)
	}
}

func TestALimitThatRanOutIsTheCause(t *testing.T) {
	t.Parallel()
	baseline := Capture(context.Background(), newRepo(t), nil)
	baseline.limit = time.Nanosecond
	wantOmitted(t, baseline.Report(), reasonMeasurementFail, "measuring took longer than 1ns")
}
