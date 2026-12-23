package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
	"github.com/arasovic/pi-worker/internal/worktree"
)

// gitRun executes one git command in dir and fails the test on any
// error, returning the trimmed output. Tests use it to inspect the
// checkouts the product created; it never changes repository state.
func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
	}
	return strings.TrimSpace(string(output))
}

// gitRefExists reports whether a ref exists in dir's repository. A
// non-zero exit is the normal "missing ref" answer for rev-parse
// --verify --quiet, not a test failure.
func gitRefExists(t *testing.T, dir, ref string) bool {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", "--verify", "--quiet", ref)
	cmd.Dir = dir
	return cmd.Run() == nil
}

// canonicalRepo resolves newGitWorkspace's directory to the path git
// itself reports: on macOS the /var temp root is a symlink, git
// resolves it to /private/var, and the product's checkout paths come
// from git's resolution. The expected path is then built literally
// with filepath.Join on the canonical root.
func canonicalRepo(t *testing.T, repo string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatalf("resolve repo path: %v", err)
	}
	return resolved
}

// chdirPlain makes a fresh temporary directory outside any repository
// the process working directory for the duration of the test, the
// non-git sibling of newGitWorkspace: --worktree must refuse it.
func chdirPlain(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	original, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(original); err != nil {
			t.Errorf("restore working directory: %v", err)
		}
	})
	return dir
}

// fakePiLog returns every request the fake Pi processes of this test have
// received so far, empty when none started.
func fakePiLog(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(os.Getenv("FAKEPI_LOG"))
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatalf("read fake Pi log: %v", err)
	}
	return string(data)
}

// newGitWorkspaceAt creates an isolated repository in the supplied
// directory, using the same one-commit setup as newGitWorkspace. Tests
// use it when the repository path itself matters, such as paths that
// contain spaces.
func newGitWorkspaceAt(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	// Keep temporary-repository tests independent of the host user's git
	// configuration and commit-signing setup.
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("HOME", t.TempDir())
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
		}
	}
	git("init", "-q")
	git("config", "user.email", "test@pi-worker")
	git("config", "user.name", "pi-worker test")
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	git("add", "file.txt")
	git("commit", "-q", "-m", "initial")
	original, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(original); err != nil {
			t.Errorf("restore working directory: %v", err)
		}
	})
	return dir
}

func repoSnapshot(t *testing.T, repo string) string {
	t.Helper()
	return gitRun(t, repo, "status", "--porcelain=v1") + "\n--refs--\n" +
		gitRun(t, repo, "for-each-ref", "--format=%(refname:short)", "refs/heads") + "\n--worktrees--\n" +
		gitRun(t, repo, "worktree", "list", "--porcelain")
}

// TestParseRunArgsRejectsInvalidWorktreeNames pins the argv-time name
// rule: a bad name is a usage error like every other one, exiting 2
// with the rejection text and the usage block, before anything runs.
func TestParseRunArgsRejectsInvalidWorktreeNames(t *testing.T) {
	cli := newTestCLI()
	rejected := []string{
		"Foo",
		"a/b",
		"-x",
		"x-",
		"x.y",
		"",
		strings.Repeat("x", 65),
	}
	for _, name := range rejected {
		t.Run("rejected "+name, func(t *testing.T) {
			code, stdout, stderr := cli.run(t, []string{"run", "--worktree", name, "--task", "work"}, "")
			if code != 2 {
				t.Fatalf("exit = %d, want 2 (stderr %q)", code, stderr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			want := "pi-worker: invalid worktree name \"" + name + "\": use 1 to 64 characters of lowercase letters, digits and hyphens, starting and ending with a letter or digit\n"
			if !strings.Contains(stderr, want) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
			}
			if !strings.Contains(stderr, "usage: pi-worker") {
				t.Fatalf("stderr = %q, want the usage block", stderr)
			}
		})
	}
}

// TestParseRunArgsAcceptsValidWorktreeNames pins the accepted spellings
// end to end: each name parses, the checkout is created, and the run
// completes.
func TestParseRunArgsAcceptsValidWorktreeNames(t *testing.T) {
	repo := canonicalRepo(t, newGitWorkspace(t))
	for _, name := range []string{"x", "version-compare", "run-2"} {
		t.Run("accepted "+name, func(t *testing.T) {
			cli := newTestCLI()
			cli.useFakePi(t, backgroundHappyScript("done"))
			code, _, stderr := cli.run(t, []string{"run", "--model", "acme/m-1", "--task", "work", "--worktree", name}, "")
			if code != 0 {
				t.Fatalf("exit = %d, stderr = %q", code, stderr)
			}
			checkout := filepath.Join(repo, ".pi-worker", "worktrees", name)
			if _, err := os.Stat(checkout); err != nil {
				t.Fatalf("checkout %s: %v", checkout, err)
			}
		})
	}
}

// TestRunWorktreeCreatesPrivateCheckout pins the whole shape of one
// worktree run: the worker is given the checkout, the checkout is a
// real git work tree on branch run/probe, and stderr carries the
// creation line verbatim — the only trace a killed run leaves, so it
// gets its own assertion (trap 6).
func TestRunWorktreeCreatesPrivateCheckout(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	cli.useFakePi(t, backgroundHappyScript("done"))
	metaPath := filepath.Join(t.TempDir(), "meta.json")
	t.Setenv("FAKEPI_META", metaPath)
	code, stdout, stderr := cli.run(t, []string{"run", "--model", "acme/m-1", "--task", "work", "--worktree", "probe"}, "")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
	// The expected path is built literally in the test, never through
	// the product's own path helper.
	checkout := filepath.Join(repo, ".pi-worker", "worktrees", "probe")
	wantLine := "pi-worker: worktree " + checkout + " on branch run/probe\n"
	if stderr := withoutRunLine(t, stderr); stderr != wantLine {
		t.Fatalf("stderr = %q, want exactly %q", stderr, wantLine)
	}
	if workspace := fakePiCwd(t, metaPath); workspace != resolvedDir(t, checkout) {
		t.Fatalf("worker workspace = %q, want %q", workspace, checkout)
	}
	// The directory is a real checkout of the source repo's HEAD, on
	// the branch the creation line named.
	if branch := gitRun(t, checkout, "rev-parse", "--abbrev-ref", "HEAD"); branch != "run/probe" {
		t.Fatalf("checkout branch = %q, want run/probe", branch)
	}
	if content, err := os.ReadFile(filepath.Join(checkout, "file.txt")); err != nil || string(content) != "one\n" {
		t.Fatalf("checkout file.txt = %q, %v; want the committed file from HEAD", content, err)
	}
	requireChangesTail(t, stdout, fakePiDoneLines(1))
}

// TestRunJSONWorktreeObject pins the document shape: a --worktree run's
// JSON result carries a worktree object with exactly the keys path and
// branch. The absence of the key without the flag is pinned by the
// existing exact-key assertion in json_contract_test, which must stay
// green unmodified.
func TestRunJSONWorktreeObject(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	cli.useFakePi(t, backgroundHappyScript("done"))
	code, stdout, stderr := cli.run(t, []string{"run", "--model", "acme/m-1", "--task", "work", "--worktree", "probe", "--json"}, "")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
	document := decodeJSONObject(t, stdout)
	worktree, ok := document["worktree"].(map[string]any)
	if !ok {
		t.Fatalf("worktree = %#v, want object", document["worktree"])
	}
	assertExactJSONKeys(t, worktree, "path", "branch")
	checkout := filepath.Join(repo, ".pi-worker", "worktrees", "probe")
	if worktree["path"] != checkout {
		t.Fatalf("worktree.path = %v, want %q", worktree["path"], checkout)
	}
	if worktree["branch"] != "run/probe" {
		t.Fatalf("worktree.branch = %v, want run/probe", worktree["branch"])
	}
}

// TestRunWorktreeRefusesTakenName pins the leftover-directory refusal:
// a second run with the same name exits 2, prints the refusal alone —
// no usage block, no JSON document — and never calls the worker. The
// refusal happens before the run record is written and before any
// worker starts, and it removes nothing: the checkout that took the
// name is still there afterwards.
func TestRunWorktreeRefusesTakenName(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	cli.useFakePi(t, backgroundHappyScript("done"))
	if code, _, stderr := cli.run(t, []string{"run", "--model", "acme/m-1", "--task", "work", "--worktree", "probe"}, ""); code != 0 {
		t.Fatalf("first run exit = %d, stderr = %q", code, stderr)
	}
	// The fake Pi log as the first run left it, so the assertion below
	// really proves the refused run never reached Pi.
	firstRun := fakePiLog(t)
	code, stdout, stderr := cli.run(t, []string{"run", "--model", "acme/m-1", "--task", "work", "--worktree", "probe"}, "")
	if code != 2 {
		t.Fatalf("second run exit = %d, want 2 (stderr %q)", code, stderr)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want no JSON document", stdout)
	}
	checkout := filepath.Join(repo, ".pi-worker", "worktrees", "probe")
	want := "worktree " + checkout + " already exists; collect it or choose another name\n"
	if !strings.Contains(stderr, want) {
		t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
	}
	if strings.Contains(stderr, "usage:") {
		t.Fatalf("stderr = %q, want no usage block", stderr)
	}
	if got := fakePiLog(t); got != firstRun {
		t.Fatalf("fake Pi log grew from %q to %q, want no request from the refused run", firstRun, got)
	}
	// The refusal must not remove what it found.
	if _, err := os.Stat(checkout); err != nil {
		t.Fatalf("checkout %s removed by the refusal: %v", checkout, err)
	}
}

// TestRunWorktreeRefusesLeftoverBranch pins the second leftover shape:
// the checkout directory removed but the branch kept, the run is still
// refused, naming the branch — written as the literal run/probe, never
// built from the product's own prefix — and the refusal removes
// nothing: the branch that took the name is still there afterwards.
func TestRunWorktreeRefusesLeftoverBranch(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	cli.useFakePi(t, backgroundHappyScript("done"))
	if code, _, stderr := cli.run(t, []string{"run", "--model", "acme/m-1", "--task", "work", "--worktree", "probe"}, ""); code != 0 {
		t.Fatalf("first run exit = %d, stderr = %q", code, stderr)
	}
	firstRun := fakePiLog(t)
	checkout := filepath.Join(repo, ".pi-worker", "worktrees", "probe")
	if err := os.RemoveAll(checkout); err != nil {
		t.Fatalf("remove checkout: %v", err)
	}
	if !gitRefExists(t, repo, "refs/heads/run/probe") {
		t.Fatalf("test setup: branch run/probe must still exist")
	}
	code, stdout, stderr := cli.run(t, []string{"run", "--model", "acme/m-1", "--task", "work", "--worktree", "probe"}, "")
	if code != 2 {
		t.Fatalf("second run exit = %d, want 2 (stderr %q)", code, stderr)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want no JSON document", stdout)
	}
	want := "branch run/probe already exists; collect it or choose another name\n"
	if !strings.Contains(stderr, want) {
		t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
	}
	if got := fakePiLog(t); got != firstRun || fakePiRequestOrder(t, os.Getenv("FAKEPI_LOG")) != "PA" {
		t.Fatalf("fake Pi log = %q, want the first run's one worker only (%q)", got, firstRun)
	}
	// The refusal must not remove what it found.
	if !gitRefExists(t, repo, "refs/heads/run/probe") {
		t.Fatalf("branch run/probe removed by the refusal")
	}
}

// TestRunWorktreeRefusesGitCollision pins the refusal for the states
// only git can see: a branch literally named "run" makes git refuse to
// create refs/heads/run/probe, neither pre-check names it, and the
// failed git worktree add must refuse the run exactly like the
// pre-checks do — exit 2, the message carrying git's own refusal text
// and no usage block, nothing on stdout, no worker, and no run record.
// The record-directory assertion is what pins that the refusal happens
// before the run record is written: nothing may claim the run started.
func TestRunWorktreeRefusesGitCollision(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	gitRun(t, repo, "branch", "run")
	cli.useFakePi(t, backgroundHappyScript("done"))
	logDir := t.TempDir()
	cli.env.recordsDir = func() (string, error) { return logDir, nil }

	code, stdout, stderr := cli.run(t, []string{"run", "--model", "acme/m-1", "--task", "work", "--worktree", "probe"}, "")
	if code != 2 {
		t.Fatalf("exit = %d, want 2 (stderr %q)", code, stderr)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want no JSON document", stdout)
	}
	// The message names the checkout and carries git's own words, so
	// the caller can see why the checkout could not be created.
	checkout := filepath.Join(repo, ".pi-worker", "worktrees", "probe")
	if !strings.Contains(stderr, "create worktree "+checkout) {
		t.Fatalf("stderr = %q, want it to name the checkout", stderr)
	}
	if !strings.Contains(stderr, "cannot lock ref 'refs/heads/run/probe'") {
		t.Fatalf("stderr = %q, want git's own refusal text", stderr)
	}
	if strings.Contains(stderr, "usage:") {
		t.Fatalf("stderr = %q, want no usage block", stderr)
	}
	if got := fakePiLog(t); got != "" {
		t.Fatalf("fake Pi log = %q, want no request for the refused run", got)
	}
	records, err := filepath.Glob(filepath.Join(logDir, "*.jsonl"))
	if err != nil {
		t.Fatalf("list record dir: %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("records = %v, want none: the refusal happens before any run record is written", records)
	}
}

// TestRunWorktreePreparationExitPrecedence pins the three observable exits
// from worktree preparation: a caller-fixable refusal is 2, an expired run
// is 7, and a cancelled run is 8. The cases exercise distinct preparation
// outcomes and confirm that each keeps its own exit classification.
func TestRunWorktreePreparationExitPrecedence(t *testing.T) {
	tests := []struct {
		name       string
		context    func() context.Context
		wantCode   int
		wantOutput string
	}{
		{
			name: "refusal",
			context: func() context.Context {
				return context.Background()
			},
			wantCode:   2,
			wantOutput: "already exists; collect it or choose another name",
		},
		{
			name: "deadline",
			context: func() context.Context {
				ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Minute))
				defer cancel()
				return ctx
			},
			wantCode:   7,
			wantOutput: "context deadline exceeded",
		},
		{
			name: "cancellation",
			context: func() context.Context {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx
			},
			wantCode:   8,
			wantOutput: "resolve repository root",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cli := newTestCLI()
			repo := canonicalRepo(t, newGitWorkspace(t))
			if test.name == "refusal" {
				path := filepath.Join(repo, ".pi-worker", "worktrees", "probe")
				if err := os.MkdirAll(path, 0o755); err != nil {
					t.Fatalf("make leftover worktree directory: %v", err)
				}
			}
			cli.useFakePi(t, backgroundHappyScript("done"))
			code, stdout, stderr := cli.runContext(t, test.context(), []string{
				"run", "--model", "acme/m-1", "--task", "work", "--worktree", "probe",
			}, "")
			if code != test.wantCode {
				t.Fatalf("exit = %d, want %d; stderr = %q", code, test.wantCode, stderr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.Contains(stderr, test.wantOutput) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr, test.wantOutput)
			}
			if got := fakePiLog(t); got != "" {
				t.Fatalf("fake Pi log = %q, want no request during preparation", got)
			}
		})
	}
}

// TestRunWorktreeLeftBehind pins that nothing is ever removed: the
// checkout and its branch still exist after the run finished.
func TestRunWorktreeLeftBehind(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	cli.useFakePi(t, backgroundHappyScript("done"))
	if code, _, stderr := cli.run(t, []string{"run", "--model", "acme/m-1", "--task", "work", "--worktree", "probe"}, ""); code != 0 {
		t.Fatalf("run exit = %d, stderr = %q", code, stderr)
	}
	checkout := filepath.Join(repo, ".pi-worker", "worktrees", "probe")
	if _, err := os.Stat(checkout); err != nil {
		t.Fatalf("checkout %s gone after the run: %v", checkout, err)
	}
	if !gitRefExists(t, repo, "refs/heads/run/probe") {
		t.Fatalf("branch run/probe missing after the run")
	}
}

// TestRunWorktreeFailedRunKeepsCheckout pins that a failed run leaves
// its checkout behind exactly like a successful one: a worker that
// fails must not take the checkout or its branch with it, or the next
// run with the same name would silently get a fresh start instead of
// the refusal a leftover earns.
func TestRunWorktreeFailedRunKeepsCheckout(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	// Pi refuses the prompt, so the worker fails.
	failing := backgroundHappyScript("done")
	failing.Triggers["prompt"] = []script.Step{{Response: &script.Response{Success: false, Error: "agent failed"}}}
	cli.useFakePi(t, failing)
	code, _, stderr := cli.run(t, []string{"run", "--model", "acme/m-1", "--task", "work", "--worktree", "probe"}, "")
	if code != 5 {
		t.Fatalf("exit = %d, want 5 (stderr %q)", code, stderr)
	}
	checkout := filepath.Join(repo, ".pi-worker", "worktrees", "probe")
	if _, err := os.Stat(checkout); err != nil {
		t.Fatalf("checkout %s gone after the failed run: %v", checkout, err)
	}
	if !gitRefExists(t, repo, "refs/heads/run/probe") {
		t.Fatalf("branch run/probe missing after the failed run")
	}
}

// TestRunWorktreeRequiresGitWorkTree pins the outside-a-repository
// refusal: --worktree exits 2 with the work-tree message, alone, with
// no usage block and no JSON document.
func TestRunWorktreeRequiresGitWorkTree(t *testing.T) {
	cli := newTestCLI()
	chdirPlain(t)
	code, stdout, stderr := cli.run(t, []string{"run", "--model", "acme/m-1", "--task", "work", "--worktree", "probe"}, "")
	if code != 2 {
		t.Fatalf("exit = %d, want 2 (stderr %q)", code, stderr)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want no JSON document", stdout)
	}
	want := "--worktree requires the current directory to be inside a git work tree\n"
	if !strings.Contains(stderr, want) {
		t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
	}
	if strings.Contains(stderr, "usage:") {
		t.Fatalf("stderr = %q, want no usage block", stderr)
	}
}

// prepareWorktree is a test-only helper that delegates to the
// worktree package and converts Prepared into the (path, branch, err)
// tuple the CLI-facing tests expect.
func prepareWorktree(ctx context.Context, cwd, name string) (path, branch string, err error) {
	p, err := worktree.Prepare(ctx, cwd, name)
	return p.Path, p.Branch, err
}
