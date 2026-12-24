package gitchange

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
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
	}{
		{name: "outside a work tree", reason: reasonWorkTreeUnconfirmed,
			before: func(t *testing.T, dir string) { remove(t, dir, ".git") }},
		{name: "context already done", ctx: ended, reason: reasonContextDone},
		{name: "unborn head", reason: reasonUnbornHead,
			before: func(t *testing.T, dir string) {
				remove(t, dir, ".git")
				git(t, dir, "init", "-q")
			}},
		{name: "workspace removed by the run", reason: reasonMeasurementFail,
			work: func(t *testing.T, dir string) { remove(t, dir, ".") }},
		{name: "first inspection failed", reason: reasonMeasurementFail, before: corruptIndex,
			work: func(t *testing.T, dir string) { remove(t, dir, ".git/index") }},
		{name: "second inspection failed", reason: reasonMeasurementFail,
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
			compared, err := baseline.Compare()
			if err != nil {
				t.Fatal(err)
			}
			report := compared.Report()

			wantOmitted(t, report, test.reason)
			if report.Git != nil {
				t.Errorf("git = %+v, want none", report.Git)
			}
		})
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
	if err := os.Symlink(script, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
}

// failGit makes the first git command containing match fail.
func failGit(t *testing.T, match string) (failed func() bool) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	count := filepath.Join(t.TempDir(), "count")
	t.Setenv("FAKE_GIT_REAL", real)
	t.Setenv("FAKE_GIT_MATCH", match)
	t.Setenv("FAKE_GIT_NTH", "1")
	t.Setenv("FAKE_GIT_COUNT", count)
	useFakeGit(t, os.Getenv("PATH"))
	return func() bool {
		_, err := os.Stat(count)
		return err == nil
	}
}

// One failed command omits the whole manifest, even when later ones succeed.
func TestAFailedGitCommandOmitsTheManifest(t *testing.T) {
	for name, command := range map[string]string{
		"state at capture":   "stash list",
		"trust at capture":   "config --get core.excludesFile",
		"listing at the end": "ls-tree",
	} {
		t.Run(name, func(t *testing.T) {
			dir := newRepo(t)
			failed := failGit(t, command)

			report := measure(t, dir, nil, func() { write(t, dir, "file.txt", "two\n") })

			if !failed() {
				t.Fatalf("no command matched %q", command)
			}
			wantOmitted(t, report, reasonMeasurementFail)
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
