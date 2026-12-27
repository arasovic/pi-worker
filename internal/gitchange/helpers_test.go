package gitchange

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/arasovic/pi-worker/internal/testutil/gitenv"
)

// template is a repository whose one commit holds file.txt. Tests copy it,
// which costs far less than building one with git.
var template string

func TestMain(m *testing.M) {
	gitenv.UnsetRepository()
	home, err := os.MkdirTemp("", "gitchange-home")
	if err != nil {
		log.Fatal(err)
	}
	// Set once for the whole binary, so that tests can run in parallel.
	os.Setenv("HOME", home)
	os.Unsetenv("XDG_CONFIG_HOME") // so that the default below HOME applies
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	// git --literal-pathspecs sets this for its hooks. A pattern has to work
	// there too.
	os.Setenv("GIT_LITERAL_PATHSPECS", "1")
	// git's own directory first: the macOS /usr/bin/git is a shim that costs
	// more than most git commands.
	if out, err := exec.Command("git", "--exec-path").Output(); err == nil {
		os.Setenv("PATH", strings.TrimSpace(string(out))+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	template = filepath.Join(home, "template")
	if err := buildTemplate(template); err != nil {
		log.Fatal(err)
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

func buildTemplate(dir string) error {
	if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("one\n"), 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "test@pi-worker"},
		{"config", "user.name", "pi-worker test"},
		{"config", "gc.auto", "0"},
		{"add", "file.txt"},
		{"commit", "-q", "-m", "initial"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %w\n%s", args, err, out)
		}
	}
	return nil
}

func git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// newRepo returns a copy of the template repository. The spaces in its path cover
// paths with a space, also at the end, everywhere.
func newRepo(t testing.TB) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "a repo ")
	copyRepo(t, dir)
	return dir
}

// copyRepo puts a copy of the template at dir, also inside another repository.
func copyRepo(t testing.TB, dir string) {
	t.Helper()
	if err := os.CopyFS(dir, os.DirFS(template)); err != nil {
		t.Fatal(err)
	}
}

func write(t testing.TB, dir, path, content string) {
	t.Helper()
	full := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// rewrite replaces the content and puts the old modification time back.
func rewrite(t testing.TB, dir, path, content string) {
	t.Helper()
	full := filepath.Join(dir, path)
	before, err := os.Stat(full)
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, path, content)
	if err := os.Chtimes(full, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
}

func symlink(t testing.TB, dir, path, target string) {
	t.Helper()
	if err := os.Symlink(target, filepath.Join(dir, path)); err != nil {
		t.Fatal(err)
	}
}

func chmod(t testing.TB, dir, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(filepath.Join(dir, path), mode); err != nil {
		t.Fatal(err)
	}
}

func remove(t testing.TB, dir, path string) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(dir, path)); err != nil {
		t.Fatal(err)
	}
}

func commitAll(t testing.TB, dir string) {
	t.Helper()
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "work")
}

// measure captures dir, lets each task work and settle in turn, and reports.
// A task with a claim and no work never starts.
func measure(t testing.TB, dir string, claims [][]string, tasks ...func()) Report {
	t.Helper()
	baseline := Capture(context.Background(), dir, claims)
	for task, work := range tasks {
		work()
		baseline.Settle(task)
	}
	return baseline.Report()
}

// wantFiles checks a complete manifest, one line for each entry in order.
func wantFiles(t testing.TB, changes *Changes, want ...string) {
	t.Helper()
	if changes.Omitted != "" || changes.Truncated || changes.TotalFiles != len(want) {
		t.Errorf("manifest = omitted %q, truncated %v, total %d, want %d complete entries",
			changes.Omitted, changes.Truncated, changes.TotalFiles, len(want))
	}
	if got := fileLines(changes); !slices.Equal(got, want) {
		t.Errorf("files:\n got %q\nwant %q", got, want)
	}
}

func fileLines(changes *Changes) []string {
	var lines []string
	for _, f := range changes.Files {
		line := fmt.Sprintf("%s %s +%d -%d", f.Status, f.Path, f.Added, f.Deleted)
		for _, flag := range []struct {
			set  bool
			name string
		}{{f.Binary, "binary"}, {f.Directory, "dir"}, {f.DirtyBefore, "dirtyBefore"}, {f.NoFinalNewline, "noFinalNewline"}} {
			if flag.set {
				line += " " + flag.name
			}
		}
		lines = append(lines, line)
	}
	return lines
}

// wantOmitted checks that nothing is claimed about the changes, and that a run
// with declarations gets no verdict either. cause is a part of the stated
// cause, and empty when there must be none.
func wantOmitted(t testing.TB, report Report, reason, cause string) {
	t.Helper()
	if want := (&Changes{Omitted: reason, Cause: report.Changes.Cause}); !reflect.DeepEqual(report.Changes, want) {
		t.Errorf("changes = %+v, want only the reason %q", *report.Changes, reason)
	}
	if got := report.Changes.Cause; !strings.Contains(got, cause) || (got == "") != (cause == "") {
		t.Errorf("cause = %q, want %q", got, cause)
	}
	if report.Writes != nil && !reflect.DeepEqual(report.Writes, SkippedManifestUnavailable()) {
		t.Errorf("writes = %+v, want a skipped check", *report.Writes)
	}
}

// wantUndeclared checks a write check that was made and not truncated.
func wantUndeclared(t testing.TB, report Report, paths ...string) {
	t.Helper()
	want := &WriteCheck{Undeclared: paths, UndeclaredCount: len(paths)}
	if !reflect.DeepEqual(report.Writes, want) {
		t.Errorf("writes = %+v, want %+v", report.Writes, want)
	}
}
