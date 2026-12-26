package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// An unfinished or broken worktree must not get in the way of the others.
func TestEachWorktreeIsJudgedByItself(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	gitRun(t, root, "worktree", "add", "-q", "--detach", filepath.Join(filepath.Dir(root), "elsewhere"))
	gitRun(t, root, "worktree", "add", "-q", "-b", "run/Not_A_Name", filepath.Join(managedDir(root), "Not_A_Name"))
	gitRun(t, root, "branch", "run/without-checkout")
	want := []struct {
		name     string
		breakGit func(path string)
		problem  string // what it starts with
	}{
		{name: "detached", breakGit: func(path string) { gitRun(t, path, "checkout", "-q", "--detach") }, problem: "it is on no branch"},
		{name: "fine"},
		{name: "gone", breakGit: func(path string) { os.RemoveAll(path) }, problem: `git says "prunable`},
		{name: "in-the-making", breakGit: func(path string) { gitRun(t, root, "worktree", "lock", "--reason", "at work", path) }, problem: `git says "locked at work"`},
		{name: "on-another", breakGit: func(path string) { gitRun(t, path, "checkout", "-q", "-b", "topic") }, problem: `it is on branch "topic"`},
		{name: "unreadable", breakGit: func(path string) { os.WriteFile(filepath.Join(path, ".git"), []byte("x"), 0o600) }, problem: "git -c status"},
	}
	for _, tc := range want {
		made := mustPrepare(t, root, tc.name)
		if tc.breakGit != nil {
			tc.breakGit(made.Path)
		}
	}

	got := mustList(t, root)
	if len(got) != len(want) {
		t.Fatalf("List = %+v, want the %d managed worktrees", got, len(want))
	}
	for i, tc := range want {
		if got[i].Name != tc.name || !strings.HasPrefix(got[i].Problem, tc.problem) || (tc.problem == "") != (got[i].Problem == "") {
			t.Errorf("List[%d] = %+v, want %s with problem %q", i, got[i], tc.name, tc.problem)
		}
		err := Remove(t.Context(), root, got[i])
		if removed := err == nil; removed != (tc.problem == "") {
			t.Errorf("Remove %s = %v, want it removed only without a problem", tc.name, err)
		}
	}
}

// Nothing is merged into a branch that has no commit yet.
func TestListOnABranchWithoutACommit(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	made := mustPrepare(t, root, "alpha")
	gitRun(t, root, "checkout", "-q", "--orphan", "blank")
	want := []Entry{{Name: made.Name, Path: made.Path, Branch: made.Branch}}
	if got := mustList(t, root); !slices.Equal(got, want) {
		t.Errorf("List = %+v, want %+v", got, want)
	}
}

func TestListFailsWhenAStepFails(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	mustPrepare(t, root, "alpha")
	injected := errors.New("injected")
	for _, step := range []string{"rev-parse --git-dir", "rev-parse --verify --quiet HEAD", "worktree list", "for-each-ref"} {
		repo := gitWith(func(_ context.Context, command string) error {
			if strings.HasPrefix(command, step) {
				return injected
			}
			return nil
		})
		if entries, err := repo.list(t.Context(), root); entries != nil || !errors.Is(err, injected) {
			t.Errorf("%s fails: list = %+v, %v, want the failure", step, entries, err)
		}
	}

	// A cancel is no problem of the worktree that was being looked at.
	ctx, cancel := context.WithCancel(t.Context())
	repo := gitWith(func(_ context.Context, command string) error {
		if strings.HasPrefix(command, "-c status") {
			cancel()
		}
		return nil
	})
	if entries, err := repo.list(ctx, root); entries != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: list = %+v, %v, want the cancel", entries, err)
	}
}
