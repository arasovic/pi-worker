package releasenotice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSelectedVersions(t *testing.T) {
	const module = "example.com/pi-worker/not-a-dependency"
	answer := func(stdout string) goCommand {
		return func(_ context.Context, dir string, _ ...string) (goRun, error) {
			if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
				return goRun{}, err
			}
			return goRun{stdout: stdout + "\n"}, nil
		}
	}
	fail := func(stderr string) goCommand {
		return func(context.Context, string, ...string) (goRun, error) {
			return goRun{stderr: stderr}, errors.New("exit status 1")
		}
	}
	for _, test := range []struct {
		name    string
		run     goCommand
		version string
		errors  []string
	}{
		{name: "own version", run: answer(module + " v1.0.0"), version: "v1.0.0"},
		{name: "replaced by another version", run: answer(module + " " + module + " v1.1.0"), version: "v1.1.0"},

		{name: "replaced by another module", run: answer(module + " example.com/other v1.1.0"),
			errors: []string{module, "replaced by example.com/other, a different module"}},
		{name: "replaced by a directory", run: answer(module + " ../localdep "),
			errors: []string{module, "replaced by the local directory ../localdep"}},
		{name: "replaced by a directory with a space", run: answer(module + " ../local dep "),
			errors: []string{module, "replaced by the local directory ../local dep"}},
		{name: "empty version", run: answer(module + " "), errors: []string{module, "empty version"}},
		{name: "no version column", run: answer(module), errors: []string{module, "not in the build list"}},
		{name: "another module only", run: answer("example.com/other v9.9.9"), errors: []string{module, "not in the build list"}},

		// The real command, which explains itself on stderr.
		{name: "unknown to the build", run: runGo, errors: []string{module, "not a known dependency"}},
		{name: "failure after downloads", run: fail("go: downloading example.com/a v1.0.0\n\ngo: broken\n"),
			errors: []string{"exit status 1: go: broken"}},
		{name: "failure without a reason", run: fail("go: downloading example.com/a v1.0.0\n"),
			errors: []string{"failed without an explanation"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			versions, err := selectedVersions(t.Context(), test.run, []dependency{{Module: module}})
			if test.errors == nil {
				if err != nil || versions[module] != test.version {
					t.Fatalf("selectedVersions() = %v, %v, want %s", versions, err, test.version)
				}
				return
			}
			if !errors.Is(err, errNoSelectedVersion) {
				t.Fatalf("selectedVersions() = %v, %v, want %v", versions, err, errNoSelectedVersion)
			}
			for _, want := range test.errors {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want %q in it", err, want)
				}
			}
		})
	}
}
