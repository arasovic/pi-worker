package worktree

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arasovic/pi-worker/internal/testutil/gitenv"
)

// template is a one-commit repository that newRepo copies.
var template string

func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	gitenv.UnsetRepository()
	home, err := os.MkdirTemp("", "worktree-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(home)
	// Git must not read the configuration of this user or machine. Setting it
	// once for the process lets the tests run in parallel.
	os.Setenv("HOME", home)
	os.Setenv("XDG_CONFIG_HOME", home)
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	os.Unsetenv("GIT_CONFIG_GLOBAL")
	template = filepath.Join(home, "template")
	if err := makeTemplate(template); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return m.Run()
}

func makeTemplate(dir string) error {
	if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("one\n"), 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", "--template="},
		{"config", "user.email", "test@pi-worker"},
		{"config", "user.name", "pi-worker test"},
		// Otherwise commit starts git maintenance in the background, and the
		// copies meet its lock file.
		{"config", "gc.auto", "0"},
		{"add", "file.txt"},
		{"commit", "-q", "-m", "initial"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %w: %s", args, err, out)
		}
	}
	return nil
}

// physicalTempDir is a temporary directory in the spelling git reports.
func physicalTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// newRepo returns a fresh repository. The spaces in its path cover paths with a
// space, also at the end, everywhere.
func newRepo(t *testing.T) string {
	t.Helper()
	root := filepath.Join(physicalTempDir(t), "a repo ")
	if err := os.CopyFS(root, os.DirFS(template)); err != nil {
		t.Fatal(err)
	}
	return root
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// gitWith runs real git after before, which may change the repository or fail
// the command in its place.
func gitWith(before func(ctx context.Context, command string) error) repository {
	return repository{git: func(ctx context.Context, dir string, args ...string) (string, error) {
		if err := before(ctx, strings.Join(args, " ")); err != nil {
			return "", err
		}
		return runGit(ctx, dir, args...)
	}}
}

func mustPrepare(t *testing.T, cwd, name string) Prepared {
	t.Helper()
	prepared, err := Prepare(t.Context(), cwd, name)
	if err != nil {
		t.Fatalf("Prepare %s: %v", name, err)
	}
	return prepared
}

func mustList(t *testing.T, cwd string) []Entry {
	t.Helper()
	entries, err := List(t.Context(), cwd)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return entries
}

// entryOf is the listing of a prepared worktree.
func entryOf(p Prepared, dirty, merged bool) Entry {
	return Entry{Name: p.Name, Path: p.Path, Branch: p.Branch, Dirty: dirty, Merged: merged}
}

// pairLeft reports whether the checkout and the branch of p still exist.
func pairLeft(root string, p Prepared) (checkout, branch bool) {
	_, err := os.Lstat(p.Path)
	cmd := exec.Command("git", "rev-parse", "--verify", "--quiet", "refs/heads/"+p.Branch)
	cmd.Dir = root
	return err == nil, cmd.Run() == nil
}

func requirePair(t *testing.T, root string, p Prepared) {
	t.Helper()
	if checkout, branch := pairLeft(root, p); !checkout || !branch {
		t.Errorf("%s: checkout left = %v, branch left = %v, want both", p.Name, checkout, branch)
	}
}

func requireGone(t *testing.T, root string, p Prepared) {
	t.Helper()
	if checkout, branch := pairLeft(root, p); checkout || branch {
		t.Errorf("%s: checkout left = %v, branch left = %v, want neither", p.Name, checkout, branch)
	}
}
