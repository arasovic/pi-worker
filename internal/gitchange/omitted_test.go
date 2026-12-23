package gitchange

import (
	"context"
	"fmt"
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

// failGitOnce puts a git on PATH that fails the first command matching the
// shell pattern and passes everything else to the real one.
func failGitOnce(t *testing.T, pattern string) (failed func() bool) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "failed")
	script := fmt.Sprintf("#!/bin/sh\nif [ ! -e '%s' ]; then case \"$*\" in *\"%s\"*) : >'%s'; exit 2;; esac; fi\nexec '%s' \"$@\"\n",
		marker, pattern, marker, real)
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() bool {
		_, err := os.Stat(marker)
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
			failed := failGitOnce(t, command)

			report := measure(t, dir, nil, func() { write(t, dir, "file.txt", "two\n") })

			if !failed() {
				t.Fatalf("no command matched %q", command)
			}
			wantOmitted(t, report, reasonMeasurementFail)
		})
	}
}

func TestCaptureIsBoundedByItsOwnLimit(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexec /bin/sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	started := time.Now()
	baseline := capture(context.Background(), t.TempDir(), nil, 50*time.Millisecond)

	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Errorf("capture took %v, want it cut off by its limit", elapsed)
	}
	if baseline.before != nil {
		t.Errorf("before = %+v, want none", baseline.before)
	}
}
