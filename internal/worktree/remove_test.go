package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/arasovic/pi-worker/internal/testutil/gitenv"
)

func TestRemoveRefusesWhatDiffersFromTheListing(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	clean := mustPrepare(t, root, "clean")
	dirty := mustPrepare(t, root, "dirty")
	ahead := mustPrepare(t, root, "ahead")
	// An untracked file counts even when the user hides untracked files.
	gitRun(t, root, "config", "status.showUntrackedFiles", "no")
	if err := os.WriteFile(filepath.Join(dirty.Path, "untracked.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, ahead.Path, "commit", "-q", "--allow-empty", "-m", "ahead")
	listed := []Entry{entryOf(ahead, false, false), entryOf(clean, false, true), entryOf(dirty, true, true)}
	if got := mustList(t, root); !slices.Equal(got, listed) {
		t.Fatalf("List = %+v, want %+v", got, listed)
	}

	otherPath, otherBranch := entryOf(clean, false, true), entryOf(clean, false, true)
	otherPath.Path = dirty.Path
	otherBranch.Branch = "run/other"
	for name, tc := range map[string]struct {
		expected Entry
		want     string
	}{
		"other path":      {otherPath, `worktree "clean" changed: retry`},
		"other branch":    {otherBranch, `worktree "clean" changed: retry`},
		"became dirty":    {entryOf(dirty, false, true), `worktree "dirty" changed: retry`},
		"became unmerged": {entryOf(ahead, false, true), `worktree "ahead" changed: retry`},
		"gone":            {Entry{Name: "ghost", Merged: true}, `worktree "ghost" not found: retry`},
	} {
		if err := Remove(t.Context(), root, tc.expected); err == nil || err.Error() != tc.want {
			t.Errorf("%s: Remove = %v, want %q", name, err, tc.want)
		}
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Remove(ended, root, entryOf(clean, false, true)); !errors.Is(err, context.Canceled) {
		t.Errorf("Remove with an ended context = %v, want context.Canceled", err)
	}
	if got := mustList(t, root); !slices.Equal(got, listed) {
		t.Errorf("List after the refusals = %+v, want %+v", got, listed)
	}
}

// Seen from inside, every branch is merged, because it is the HEAD itself. The
// removal would also take away the directory that the command runs in.
func TestRemoveRefusesTheCheckoutThatTheCallerIsIn(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	alpha, beside := mustPrepare(t, root, "alpha"), mustPrepare(t, root, "alpha-2")
	sub, link := filepath.Join(alpha.Path, "sub"), root+"-link"
	if err := errors.Join(os.Mkdir(sub, 0o755), os.Symlink(sub, link)); err != nil {
		t.Fatal(err)
	}
	const want = `refuse to remove worktree "alpha": the current directory is in it`
	for _, dir := range []string{alpha.Path, sub, link} {
		if err := Remove(t.Context(), dir, entryOf(alpha, false, true)); err == nil || err.Error() != want {
			t.Errorf("Remove from %s = %v, want %q", dir, err, want)
		}
		requirePair(t, root, alpha)
	}
	if err := Remove(t.Context(), beside.Path, entryOf(alpha, false, true)); err != nil {
		t.Errorf("Remove from another worktree: %v", err)
	}
	requireGone(t, root, alpha)
}

func TestRemoveDeletesAMergedBranchWhoseUpstreamIsBehind(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	alpha := mustPrepare(t, root, "alpha")
	gitRun(t, root, "branch", "behind")
	gitRun(t, root, "branch", "--set-upstream-to=behind", alpha.Branch)
	gitRun(t, alpha.Path, "commit", "-q", "--allow-empty", "-m", "ahead")
	gitRun(t, root, "merge", "-q", alpha.Branch)
	if err := Remove(t.Context(), root, entryOf(alpha, false, true)); err != nil {
		t.Errorf("Remove: %v", err)
	}
	requireGone(t, root, alpha)
}

func TestFailedRemoveKeepsOrRestoresTheCheckout(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		fails        []string
		commits      string // the step right before which the branch gets a commit
		want         string // %[1]q is the checkout path
		checkoutLeft bool
	}{
		"checkout cannot be removed": {
			fails:        []string{"worktree remove"},
			want:         `remove worktree %[1]q: injected`,
			checkoutLeft: true,
		},
		"branch got a commit": {
			commits:      "worktree remove",
			want:         `delete branch "run/alpha": it is not merged any more; checkout %[1]q restored from branch "run/alpha"`,
			checkoutLeft: true,
		},
		"branch cannot be deleted": {
			fails:        []string{"branch -D"},
			want:         `delete branch "run/alpha": injected; checkout %[1]q restored from branch "run/alpha"`,
			checkoutLeft: true,
		},
		"restore fails too": {
			fails: []string{"branch -D", "worktree add"},
			want:  `delete branch "run/alpha": injected; restore checkout %[1]q from branch "run/alpha" failed: injected`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := newRepo(t)
			alpha := mustPrepare(t, root, "alpha")
			// The caller gives up at the failing step, so only a context of
			// its own lets the restore run.
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			repo := gitWith(func(callCtx context.Context, command string) error {
				if strings.HasPrefix(command, "worktree add ") && gitenv.CtrlCReaches(callCtx, t) {
					t.Error("a second Ctrl-C ends the restore")
				}
				if tc.commits != "" && strings.HasPrefix(command, tc.commits) {
					gitRun(t, alpha.Path, "commit", "-q", "--allow-empty", "-m", "late")
				}
				if slices.ContainsFunc(tc.fails, func(step string) bool { return strings.HasPrefix(command, step) }) {
					cancel()
					return errors.New("injected")
				}
				return nil
			})

			err := repo.remove(ctx, root, entryOf(alpha, false, true))

			if want := fmt.Sprintf(tc.want, alpha.Path); err == nil || err.Error() != want {
				t.Errorf("Remove = %v, want %q", err, want)
			}
			if checkout, branch := pairLeft(root, alpha); checkout != tc.checkoutLeft || !branch {
				t.Errorf("checkout left = %v, branch left = %v, want %v and true", checkout, branch, tc.checkoutLeft)
			}
		})
	}
}
