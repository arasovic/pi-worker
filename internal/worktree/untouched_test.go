package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemoveUntouchedRefuses(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	alpha := mustPrepare(t, root, "alpha")
	beta := mustPrepare(t, root, "beta")
	dirty := mustPrepare(t, root, "dirty")
	ahead := mustPrepare(t, root, "ahead")
	if err := os.WriteFile(filepath.Join(dirty.Path, "untracked.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, ahead.Path, "commit", "-q", "--allow-empty", "-m", "ahead")
	change := func(edit func(*Prepared)) Prepared {
		changed := alpha
		edit(&changed)
		return changed
	}
	ghost := Prepared{Name: "ghost", Path: filepath.Join(managedDir(root), "ghost"), Branch: "run/ghost", Head: alpha.Head}

	for name, tc := range map[string]struct {
		expected Prepared
		want     string
	}{
		"missing path":             {change(func(p *Prepared) { p.Path = "/nonexistent" }), "does not match computed"},
		"path of another checkout": {change(func(p *Prepared) { p.Path = beta.Path }), "does not match computed"},
		"other branch":             {change(func(p *Prepared) { p.Branch = "run/other" }), `expected branch "run/other" does not match`},
		"no head":                  {change(func(p *Prepared) { p.Head = "" }), "expected head is empty"},
		"gone":                     {ghost, "no such file or directory"},
		"dirty":                    {dirty, `refuse to remove worktree "dirty": checkout is dirty`},
		"HEAD moved":               {ahead, `worktree "ahead" changed: retry`},
	} {
		if err := RemoveUntouched(t.Context(), root, tc.expected); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: RemoveUntouched = %v, want %q", name, err, tc.want)
		}
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if err := RemoveUntouched(ended, root, alpha); !errors.Is(err, context.Canceled) {
		t.Errorf("RemoveUntouched with an ended context = %v, want context.Canceled", err)
	}
	gitRun(t, root, "worktree", "lock", alpha.Path)
	if err := RemoveUntouched(t.Context(), root, alpha); err == nil || !strings.Contains(err.Error(), "locked working tree") {
		t.Errorf("RemoveUntouched of a locked worktree = %v, want a refusal", err)
	}
	for _, kept := range []Prepared{alpha, beta, dirty, ahead} {
		requirePair(t, root, kept)
	}
}

func TestRemoveUntouchedLooksAtNoOtherWorktree(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	alpha := mustPrepare(t, root, "alpha")
	// A managed branch without its checkout breaks the listing.
	gitRun(t, root, "branch", "run/broken")

	if err := RemoveUntouched(t.Context(), root, alpha); err != nil {
		t.Errorf("RemoveUntouched = %v", err)
	}
	requireGone(t, root, alpha)
}

func TestRemoveUntouchedKeepsABranchThatMoves(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ before, want string }{
		"before its head is checked": {"rev-parse --verify", `worktree "alpha" changed: retry`},
		// Only the compare and delete of update-ref can notice this one.
		"after every check": {"worktree remove", "restored from branch"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := newRepo(t)
			alpha := mustPrepare(t, root, "alpha")
			moved := ""
			repo := gitWith(func(_ context.Context, command string) error {
				if strings.HasPrefix(command, tc.before) {
					gitRun(t, alpha.Path, "commit", "-q", "--allow-empty", "-m", "moved")
					moved = gitRun(t, alpha.Path, "rev-parse", "HEAD")
				}
				return nil
			})

			err := repo.removeUntouched(t.Context(), root, alpha)

			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("RemoveUntouched = %v, want %q", err, tc.want)
			}
			requirePair(t, root, alpha)
			if got := gitRun(t, root, "rev-parse", alpha.Branch); got != moved {
				t.Errorf("branch = %q, want the moved %q", got, moved)
			}
		})
	}
}
