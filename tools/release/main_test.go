package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/releaseartifact"
)

const testCommit = "0123456789abcdef0123456789abcdef01234567"

func gitResponses(t *testing.T, status, head string) func(*exec.Cmd) ([]byte, error) {
	t.Helper()
	return func(cmd *exec.Cmd) ([]byte, error) {
		if len(cmd.Args) < 4 || cmd.Args[0] != "git" || cmd.Args[1] != "-C" {
			t.Fatalf("unexpected git command: %q", cmd.Args)
		}
		root := cmd.Args[2]
		switch {
		case reflect.DeepEqual(cmd.Args[3:], []string{"rev-parse", "--show-toplevel"}):
			return []byte(root + "\n"), nil
		case reflect.DeepEqual(cmd.Args[3:], []string{"status", "--short", "--untracked-files=all"}):
			return []byte(status), nil
		case reflect.DeepEqual(cmd.Args[3:], []string{"rev-parse", "HEAD"}):
			return []byte(head + "\n"), nil
		default:
			t.Fatalf("unexpected git command: %q", cmd.Args)
			return nil, nil
		}
	}
}

func TestRunGitUsesExactRootScopedStatusArguments(t *testing.T) {
	root := filepath.Join(t.TempDir(), "repo")
	var got []string
	r := newReleaser()
	r.gitOutput = func(cmd *exec.Cmd) ([]byte, error) {
		got = append([]string(nil), cmd.Args...)
		return nil, nil
	}

	if _, err := r.runGit(context.Background(), root, "status", "--short", "--untracked-files=all"); err != nil {
		t.Fatalf("runGit() unexpected error: %v", err)
	}
	want := []string{"git", "-C", root, "status", "--short", "--untracked-files=all"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("git argv = %q, want %q", got, want)
	}
}

func TestSanitizedGitEnvironmentRemovesRepositoryRedirects(t *testing.T) {
	hostEnv := []string{
		"PATH=/bin",
		"GIT_DIR=/bad/repository",
		"GIT_DIR=/another/repository",
		"GIT_WORK_TREE=/bad/worktree",
		"GIT_INDEX_FILE=/bad/index",
		"GIT_OBJECT_DIRECTORY=/bad/objects",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=/bad/alternates",
		"GIT_COMMON_DIR=/bad/common",
	}
	got := sanitizedGitEnvironment(hostEnv)
	for _, key := range []string{
		"GIT_DIR",
		"GIT_WORK_TREE",
		"GIT_INDEX_FILE",
		"GIT_OBJECT_DIRECTORY",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES",
		"GIT_COMMON_DIR",
	} {
		for _, entry := range got {
			if strings.HasPrefix(entry, key+"=") {
				t.Fatalf("sanitized environment retained %s: %q", key, entry)
			}
		}
	}
	if !reflect.DeepEqual(got, []string{"PATH=/bin"}) {
		t.Fatalf("sanitized environment = %q, want PATH only", got)
	}
}

func TestEnsureCleanWorktreeRejectsMismatchedGitTopLevel(t *testing.T) {
	root := filepath.Join(t.TempDir(), "repo")
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	for _, dir := range []string{root, elsewhere} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	r := newReleaser()
	r.gitOutput = func(cmd *exec.Cmd) ([]byte, error) {
		calls++
		if reflect.DeepEqual(cmd.Args, []string{"git", "-C", root, "rev-parse", "--show-toplevel"}) {
			return []byte(elsewhere + "\n"), nil
		}
		t.Fatalf("unexpected git command after top-level mismatch: %q", cmd.Args)
		return nil, nil
	}

	err := r.ensureCleanWorktree(context.Background(), root)
	if err == nil || !strings.Contains(err.Error(), "repository root") {
		t.Fatalf("ensureCleanWorktree() error = %v, want repository-root mismatch", err)
	}
	if calls != 1 {
		t.Fatalf("git calls = %d, want only top-level verification", calls)
	}
}

func TestEnsureCleanWorktreeRejectsUntrackedFileStatus(t *testing.T) {
	root := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	r := newReleaser()
	r.gitOutput = func(cmd *exec.Cmd) ([]byte, error) {
		switch {
		case reflect.DeepEqual(cmd.Args, []string{"git", "-C", root, "rev-parse", "--show-toplevel"}):
			return []byte(root + "\n"), nil
		case reflect.DeepEqual(cmd.Args, []string{"git", "-C", root, "status", "--short", "--untracked-files=all"}):
			return []byte("?? nested/file.txt\n"), nil
		default:
			t.Fatalf("unexpected git command: %q", cmd.Args)
			return nil, nil
		}
	}

	err := r.ensureCleanWorktree(context.Background(), root)
	if err == nil || !strings.Contains(err.Error(), "working tree has uncommitted changes") {
		t.Fatalf("ensureCleanWorktree() error = %v, want dirty-worktree error", err)
	}
}

func TestRunRejectsDirtyWorktree(t *testing.T) {
	temp := t.TempDir()
	r := newReleaser()
	r.gitOutput = gitResponses(t, "M file", testCommit)
	r.moduleCache = func(context.Context) (string, error) { return filepath.Join(temp, "modcache"), nil }
	r.runGo = func(context.Context, ...string) error { return nil }
	r.verifyNotices = func(_ []byte, _ string) error {
		return nil
	}
	r.build = func(_ context.Context, _ releaseartifact.Options) error {
		t.Fatal("runReleaseBuild should not be called when worktree is dirty")
		return nil
	}

	if err := r.release(context.Background(), []string{
		"--version", "v0.1.0",
		"--commit", testCommit,
		"--build-date", "2026-08-11T00:00:00Z",
		"--output", filepath.Join(temp, "dist"),
	}); err == nil || !strings.Contains(err.Error(), "working tree has uncommitted changes") {
		t.Fatalf("run() error = %v", err)
	}
}

func TestRunBuildsWithVerifiedOptions(t *testing.T) {
	temp := t.TempDir()
	r := newReleaser()
	r.gitOutput = gitResponses(t, "", testCommit)

	var got releaseartifact.Options
	var events []string

	r.runGo = func(_ context.Context, args ...string) error {
		if len(args) == 4 && args[0] == "-C" && args[2] == "mod" && args[3] == "verify" {
			events = append(events, "modules")
			return nil
		}
		t.Fatalf("unexpected go command: %v", args)
		return nil
	}
	r.moduleCache = func(context.Context) (string, error) { return filepath.Join(temp, "modcache"), nil }
	r.verifyNotices = func(_ []byte, _ string) error {
		events = append(events, "notices")
		return nil
	}
	r.build = func(_ context.Context, options releaseartifact.Options) error {
		events = append(events, "build")
		got = options
		return nil
	}

	if err := r.release(context.Background(), []string{
		"--version", "v0.1.0",
		"--commit", testCommit,
		"--build-date", "2026-08-11T00:00:00Z",
		"--output", filepath.Join(temp, "dist"),
	}); err != nil {
		t.Fatalf("run() unexpected error: %v", err)
	}

	wantDate := time.Date(2026, 8, 11, 0, 0, 0, 0, time.UTC)
	if got.Version != "v0.1.0" || got.Commit != testCommit || !got.BuildDate.Equal(wantDate) || got.OutputDir != filepath.Join(temp, "dist") {
		t.Fatalf("unexpected build options: %#v", got)
	}
	if !reflect.DeepEqual(events, []string{"modules", "notices", "build"}) {
		t.Fatalf("release events = %v", events)
	}
}

func TestVerifyModulesUsesRepositoryRootAndPropagatesFailure(t *testing.T) {
	root := filepath.Join(t.TempDir(), "repo")
	wantErr := errors.New("verification failed")
	r := newReleaser()
	r.runGo = func(_ context.Context, args ...string) error {
		if !reflect.DeepEqual(args, []string{"-C", root, "mod", "verify"}) {
			t.Fatalf("go command = %v", args)
		}
		return wantErr
	}

	err := r.verifyModules(context.Background(), root)
	if !errors.Is(err, wantErr) {
		t.Fatalf("verifyModules() error = %v, want wrapped failure", err)
	}
}

func TestRunUsesRepositoryRootFromNestedWorkingDirectory(t *testing.T) {
	oldCwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}
	repoRoot, err := filepath.Abs(filepath.Join(oldCwd, "..", ".."))
	if err != nil {
		t.Fatalf("resolve repository root fixture: %v", err)
	}
	nested := filepath.Join(repoRoot, "internal", "releaseartifact")
	if err := os.Chdir(nested); err != nil {
		t.Fatalf("chdir nested repository directory: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldCwd) })

	noticeData, err := os.ReadFile(filepath.Join(repoRoot, "THIRD_PARTY_NOTICES"))
	if err != nil {
		t.Fatalf("read repository notice fixture: %v", err)
	}

	var got releaseartifact.Options
	r := newReleaser()
	r.gitOutput = func(cmd *exec.Cmd) ([]byte, error) {
		if len(cmd.Args) < 4 || cmd.Args[0] != "git" || cmd.Args[1] != "-C" {
			t.Fatalf("git command = %q", cmd.Args)
		}
		rootMatch, rootErr := sameDirectory(cmd.Args[2], repoRoot)
		if rootErr != nil || !rootMatch {
			t.Fatalf("git command = %q, want repository root %q", cmd.Args, repoRoot)
		}
		switch {
		case reflect.DeepEqual(cmd.Args[3:], []string{"rev-parse", "--show-toplevel"}):
			return []byte(repoRoot + "\n"), nil
		case reflect.DeepEqual(cmd.Args[3:], []string{"status", "--short", "--untracked-files=all"}):
			return nil, nil
		case reflect.DeepEqual(cmd.Args[3:], []string{"rev-parse", "HEAD"}):
			return []byte(testCommit + "\n"), nil
		default:
			t.Fatalf("unexpected git command: %q", cmd.Args)
			return nil, nil
		}
	}
	r.runGo = func(_ context.Context, args ...string) error {
		if len(args) == 4 && args[0] == "-C" && args[2] == "mod" && args[3] == "verify" {
			rootMatch, rootErr := sameDirectory(args[1], repoRoot)
			if rootErr != nil || !rootMatch {
				t.Fatalf("go command = %v, want repository root %q", args, repoRoot)
			}
			return nil
		}
		t.Fatalf("unexpected go command: %v", args)
		return nil
	}
	r.moduleCache = func(context.Context) (string, error) { return filepath.Join(t.TempDir(), "modcache"), nil }
	r.verifyNotices = func(got []byte, _ string) error {
		if !bytes.Equal(got, noticeData) {
			t.Fatalf("notice was read from the wrong root")
		}
		return nil
	}
	r.build = func(_ context.Context, options releaseartifact.Options) error {
		got = options
		return nil
	}

	if err := r.release(context.Background(), []string{
		"--version", "v0.1.0",
		"--commit", testCommit,
		"--build-date", "2026-08-11T00:00:00Z",
		"--output", filepath.Join(t.TempDir(), "dist"),
	}); err != nil {
		t.Fatalf("run() unexpected error: %v", err)
	}
	if got.Version != "v0.1.0" {
		t.Fatalf("release build was not invoked: %#v", got)
	}
}

func TestEnsureCleanWorktreeAcceptsAlternativeSpellingOfSameRoot(t *testing.T) {
	temp := t.TempDir()
	realDir := filepath.Join(temp, "real")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(temp, "link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	r := newReleaser()
	r.gitOutput = func(cmd *exec.Cmd) ([]byte, error) {
		switch {
		case reflect.DeepEqual(cmd.Args, []string{"git", "-C", realDir, "rev-parse", "--show-toplevel"}):
			return []byte(linkDir + "\n"), nil
		case reflect.DeepEqual(cmd.Args, []string{"git", "-C", realDir, "status", "--short", "--untracked-files=all"}):
			return nil, nil
		default:
			t.Fatalf("unexpected git command: %q", cmd.Args)
			return nil, nil
		}
	}

	if err := r.ensureCleanWorktree(context.Background(), realDir); err != nil {
		t.Fatalf("ensureCleanWorktree() error = %v, want symlinked top-level accepted", err)
	}
}

func TestEnsureCleanWorktreeRejectsUnstatableRepositoryRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	reportedRoot := filepath.Join(t.TempDir(), "git-toplevel")
	// Pin the stat failure on the *reported* root, not the discovered one:
	// root comes from RepositoryRoot(), which just stat'ed go.mod inside it,
	// and `git -C root` ran successfully, so the first stat in sameDirectory
	// cannot fail in a real run. The path git reports is untrusted input and
	// can name a worktree directory that no longer exists (the repository or
	// a linked worktree was moved or deleted), so an un-stat-able reported
	// root must fail closed rather than count as a match.
	r := newReleaser()
	r.gitOutput = func(cmd *exec.Cmd) ([]byte, error) {
		switch {
		case reflect.DeepEqual(cmd.Args, []string{"git", "-C", root, "rev-parse", "--show-toplevel"}):
			return []byte(reportedRoot + "\n"), nil
		case reflect.DeepEqual(cmd.Args, []string{"git", "-C", root, "status", "--short", "--untracked-files=all"}):
			return nil, nil
		default:
			t.Fatalf("unexpected git command: %q", cmd.Args)
			return nil, nil
		}
	}

	if err := r.ensureCleanWorktree(context.Background(), root); err == nil {
		t.Fatal("ensureCleanWorktree() = nil, want an error for an un-stat-able reported repository root")
	}
}

func TestRunRejectsCommitThatDoesNotMatchHead(t *testing.T) {
	r := newReleaser()
	r.gitOutput = gitResponses(t, "", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	r.build = func(_ context.Context, _ releaseartifact.Options) error {
		t.Fatal("release build must not run for a mismatched commit")
		return nil
	}

	err := r.release(context.Background(), []string{
		"--version", "v0.1.0",
		"--commit", testCommit,
		"--build-date", "2026-08-11T00:00:00Z",
		"--output", filepath.Join(t.TempDir(), "dist"),
	})
	if err == nil || !strings.Contains(err.Error(), "does not match repository HEAD") {
		t.Fatalf("run() error = %v, want commit mismatch", err)
	}
}

func TestRunRequiresUTCBuildDate(t *testing.T) {
	if err := newReleaser().release(context.Background(), []string{
		"--version", "v0.1.0",
		"--commit", testCommit,
		"--build-date", "2026-08-11T00:00:00-07:00",
		"--output", t.TempDir(),
	}); err == nil {
		t.Fatal("expected UTC build-date validation error")
	}
}
