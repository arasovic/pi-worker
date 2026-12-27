package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestValidName(t *testing.T) {
	for _, name := range []string{"a", "z", "0", "9", "abc", "run-2", "a-b-c", strings.Repeat("x", 64)} {
		if !ValidName(name) {
			t.Errorf("ValidName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{
		"", "Foo", "a/b", "a.b", "a b", "a_b", "-x", "x-", strings.Repeat("x", 65),
		"../x", "a..b", "a//b", "a\\b", "a@b", "a+b",
	} {
		if ValidName(name) {
			t.Errorf("ValidName(%q) = true, want false", name)
		}
	}
}

func TestRefusedBeforeGit(t *testing.T) {
	repo := repository{git: func(_ context.Context, _ string, args ...string) (string, error) {
		t.Errorf("git %v was called", args)
		return "", errors.New("unexpected")
	}}
	_, err := repo.prepare(t.Context(), ".", "Foo")
	const invalid = `invalid worktree name "Foo": use 1 to 64 characters of lowercase letters, digits and hyphens, starting and ending with a letter or digit`
	if !IsRefusal(err) || err.Error() != invalid {
		t.Errorf("Prepare = %v, want the refusal %q", err, invalid)
	}
	for want, err := range map[string]error{
		`invalid worktree name "Foo"`:                              repo.remove(t.Context(), ".", Entry{Name: "Foo", Merged: true}),
		`refuse to remove worktree "ok": checkout is dirty`:        repo.remove(t.Context(), ".", Entry{Name: "ok", Dirty: true, Merged: true}),
		`refuse to remove worktree "ok": branch "b" is not merged`: repo.remove(t.Context(), ".", Entry{Name: "ok", Branch: "b"}),
		`invalid worktree name "Bar"`:                              repo.removeUntouched(t.Context(), ".", Prepared{Name: "Bar"}),
	} {
		if err == nil || err.Error() != want {
			t.Errorf("error = %v, want %q", err, want)
		}
	}
}

func TestPrepareListRemove(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	below := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(below, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "uncommitted.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if entries := mustList(t, root); len(entries) != 0 {
		t.Errorf("List of a new repository = %+v, want none", entries)
	}

	bravo := mustPrepare(t, below, "bravo")
	if got := gitRun(t, root, "status", "--porcelain"); got != "?? uncommitted.txt" {
		t.Errorf("status of the main checkout = %q, want nothing of the worktree", got)
	}
	ignore, own := filepath.Join(managedDir(root), ".gitignore"), "# edited\n"
	if err := os.WriteFile(ignore, []byte(own), 0o644); err != nil {
		t.Fatal(err)
	}
	alpha := mustPrepare(t, below, "alpha")

	want := Prepared{
		Name:   "alpha",
		Path:   filepath.Join(root, ".pi-worker", "worktrees", "alpha"),
		Branch: "run/alpha",
		Head:   gitRun(t, root, "rev-parse", "HEAD"),
	}
	if alpha != want {
		t.Errorf("Prepare = %+v, want %+v", alpha, want)
	}
	if got := gitRun(t, alpha.Path, "rev-parse", "--abbrev-ref", "HEAD"); got != "run/alpha" {
		t.Errorf("checkout branch = %q, want run/alpha", got)
	}
	if got, err := os.ReadFile(filepath.Join(alpha.Path, "file.txt")); string(got) != "one\n" {
		t.Errorf("file.txt = %q, %v, want the committed content", got, err)
	}
	if _, err := os.Lstat(filepath.Join(alpha.Path, "uncommitted.txt")); !os.IsNotExist(err) {
		t.Errorf("uncommitted file in the new checkout: %v", err)
	}
	if got, err := os.ReadFile(ignore); string(got) != own {
		t.Errorf("ignore file = %q, %v, want it kept", got, err)
	}

	// Other worktrees, branches and a tag of the same name are not ours.
	gitRun(t, root, "worktree", "add", "-b", "feature", filepath.Join(t.TempDir(), "other worktree"))
	gitRun(t, root, "branch", "unrelated")
	gitRun(t, root, "tag", "run/alpha")
	entries := []Entry{entryOf(alpha, false, true), entryOf(bravo, false, true)}
	if got := mustList(t, below); !slices.Equal(got, entries) {
		t.Fatalf("List = %+v, want %+v", got, entries)
	}

	if err := Remove(t.Context(), below, entries[0]); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	requireGone(t, root, alpha)
	requirePair(t, root, bravo)
	gitRun(t, root, "rev-parse", "--verify", "refs/tags/run/alpha")
}

func TestPrepareRefusesAndCreatesNothing(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	taken := filepath.Join(managedDir(root), "taken-path")
	if err := os.MkdirAll(taken, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, root, "branch", "run/taken-branch")
	// Two checkouts that a user has moved.
	moved := filepath.Join(physicalTempDir(t), "moved")
	gitRun(t, root, "worktree", "add", "-q", "-b", "run/moved-branch", moved+"-1")
	gitRun(t, root, "update-ref", "-d", "refs/heads/run/moved-branch")
	gitRun(t, root, "worktree", "add", "-q", "-b", "feature", filepath.Join(managedDir(root), "moved-path"))
	if err := os.Rename(filepath.Join(managedDir(root), "moved-path"), moved+"-2"); err != nil {
		t.Fatal(err)
	}
	unborn := t.TempDir()
	gitRun(t, unborn, "init", "-q")
	before := gitRun(t, root, "for-each-ref") + gitRun(t, root, "worktree", "list", "--porcelain")
	repo := gitWith(func(_ context.Context, command string) error {
		if strings.HasPrefix(command, "worktree add ") && strings.HasSuffix(command, " run/blocked") {
			return errors.New("blocked by git")
		}
		return nil
	})

	for name, tc := range map[string]struct{ cwd, name, want string }{
		"existing path":        {root, "taken-path", "worktree " + taken + " already exists; collect it or choose another name"},
		"existing branch":      {root, "taken-branch", "branch run/taken-branch already exists; collect it or choose another name"},
		"outside a repository": {t.TempDir(), "new", "--worktree requires the current directory to be inside a git work tree: git rev-parse --git-dir: exit status 128: fatal: not a git repository"},
		"no commit yet":        {unborn, "new", "the current branch has no commit yet"},
		"git refuses to add":   {root, "blocked", "create worktree " + filepath.Join(managedDir(root), "blocked") + ": blocked by git"},
		"moved, same branch":   {root, "moved-branch", "create worktree "},
		"moved, same path":     {root, "moved-path", "create worktree "},
	} {
		got, err := repo.prepare(t.Context(), tc.cwd, tc.name)
		if got != (Prepared{}) || !IsRefusal(err) || !strings.HasPrefix(err.Error(), tc.want) {
			t.Errorf("%s: Prepare = %+v, %v, want the refusal %q", name, got, err, tc.want)
		}
	}
	if got := gitRun(t, root, "for-each-ref") + gitRun(t, root, "worktree", "list", "--porcelain"); got != before {
		t.Errorf("refs and worktrees = %q, want %q", got, before)
	}
	if got, err := filepath.Glob(filepath.Join(managedDir(root), "[^.]*")); err != nil || !slices.Equal(got, []string{taken}) {
		t.Errorf("managed directory = %v, %v, want only the taken path", got, err)
	}
}

func TestPrepareReportsAnEndedContextAsSuch(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	refused := func(name string, repo repository, ctx context.Context, want error) {
		got, err := repo.prepare(ctx, root, "probe")
		if got != (Prepared{}) || !errors.Is(err, want) || IsRefusal(err) {
			t.Errorf("%s: Prepare = %+v, %v, want %v and no refusal", name, got, err, want)
		}
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	refused("cancelled", newRepository(), cancelled, context.Canceled)
	expired, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer cancel()
	refused("expired", newRepository(), expired, context.DeadlineExceeded)

	for _, step := range []string{"rev-parse --git-dir", "rev-parse --verify --quiet refs", "rev-parse --verify --quiet HEAD", "branch", "worktree add"} {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		refused("cancelled at "+step, gitWith(func(_ context.Context, command string) error {
			if strings.HasPrefix(command, step) {
				cancel()
				return errors.New("ended")
			}
			return nil
		}), ctx, context.Canceled)
	}
}

// While another start makes its worktree, the record of that one is empty for a
// moment, and git stops at it.
func TestPrepareBesideAnotherStart(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	mustPrepare(t, root, "other")
	record := filepath.Join(root, ".git", "worktrees", "other", "commondir")
	content, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(record, 0); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(100*time.Millisecond, func() { _ = os.WriteFile(record, content, 0o600) })

	mustPrepare(t, root, "probe")
}

func TestPrepareStartsAtTheHeadItReports(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	head := gitRun(t, root, "rev-parse", "HEAD")
	repo := gitWith(func(_ context.Context, command string) error {
		if strings.HasPrefix(command, "worktree add ") {
			gitRun(t, root, "commit", "-q", "--allow-empty", "-m", "the caller moves on")
		}
		return nil
	})

	got, err := repo.prepare(t.Context(), root, "probe")
	if err != nil {
		t.Fatal(err)
	}
	if checkedOut := gitRun(t, got.Path, "rev-parse", "HEAD"); got.Head != head || checkedOut != head {
		t.Errorf("Head = %q, checkout = %q, want both %q", got.Head, checkedOut, head)
	}
}
