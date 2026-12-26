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

func TestRemoveDeletesASubmoduleOnlyWhenNothingGetsLost(t *testing.T) {
	t.Parallel()
	root, lib := newRepo(t), newRepo(t)
	submodule := func(dir string, args ...string) {
		gitRun(t, dir, append([]string{"-c", "protocol.file.allow=always", "submodule"}, args...)...)
	}
	submodule(root, "add", "-q", lib, "lib")
	// Then git status in the checkout says nothing about a change in lib.
	gitRun(t, root, "config", "-f", ".gitmodules", "submodule.lib.ignore", "all")
	gitRun(t, root, "commit", "-q", "-am", "submodule")
	// From now on a clone of lib has a branch, a tag that is on no branch, and the
	// commit of the submodule, which is on neither and is fetched by its hash.
	gitRun(t, lib, "commit", "-q", "--amend", "-m", "tagged")
	gitRun(t, lib, "tag", "v1")
	gitRun(t, lib, "commit", "-q", "--amend", "-m", "on main")

	write := func(clone, name string) {
		if err := os.WriteFile(filepath.Join(clone, name), []byte("new\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, change := range map[string]func(clone string){
		"as-cloned": nil,
		"new-file": func(clone string) {
			gitRun(t, clone, "config", "status.showUntrackedFiles", "no")
			write(clone, "new.txt")
		},
		"own-commit": func(clone string) {
			gitRun(t, clone, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "own")
		},
		"stash": func(clone string) {
			write(clone, "file.txt")
			gitRun(t, clone, "-c", "user.name=t", "-c", "user.email=t@t", "stash")
		},
	} {
		checkout, want := mustPrepare(t, root, name), ""
		submodule(checkout.Path, "update", "-q", "--init")
		if change != nil {
			change(filepath.Join(checkout.Path, "lib"))
			want = "lib"
		}
		if atRisk, err := SubmoduleAtRisk(t.Context(), checkout.Path); err != nil || atRisk != want {
			t.Errorf("%s: SubmoduleAtRisk = %q, %v, want %q", name, atRisk, err, want)
		}
		err := Remove(t.Context(), root, entryOf(checkout, false, true))
		if (err != nil) != (want != "") {
			t.Errorf("%s: Remove = %v", name, err)
		}
		if err != nil {
			requirePair(t, root, checkout)
		} else {
			requireGone(t, root, checkout)
		}
	}
}

// A checkout that is half deleted looks like one with changes, and no removal
// takes it any more.
func TestRemoveGoesOnAfterCtrlC(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	alpha := mustPrepare(t, root, "alpha")
	ctx, cancel := context.WithCancel(t.Context())
	repo := gitWith(func(callCtx context.Context, command string) error {
		if strings.HasPrefix(command, "worktree remove ") {
			cancel()
		}
		if ctx.Err() != nil && gitenv.CtrlCReaches(callCtx, t) {
			t.Errorf("Ctrl-C reaches git %s", command)
		}
		return nil
	})
	if err := repo.remove(ctx, root, entryOf(alpha, false, true)); err != nil {
		t.Errorf("Remove: %v", err)
	}
	requireGone(t, root, alpha)
}

func TestRemoveReportsWhatCannotBeDeleted(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root deletes everything")
	}
	root := newRepo(t)
	alpha, beta := mustPrepare(t, root, "alpha"), mustPrepare(t, root, "beta")
	for _, dir := range []string{alpha.Path, filepath.Join(root, ".git/worktrees/beta")} {
		readOnly := filepath.Join(dir, "read-only")
		if err := errors.Join(os.MkdirAll(filepath.Join(readOnly, "stays"), 0o755), os.Chmod(readOnly, 0o500)); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(readOnly, 0o700) })
	}
	repo := repository{git: func(ctx context.Context, dir string, args ...string) (string, error) {
		out, err := runGit(ctx, dir, args...)
		if slices.Contains(args, "remove") {
			// Git deletes the files in any order. Without this one, git takes the
			// directory for a part of the main checkout.
			os.Remove(filepath.Join(alpha.Path, ".git"))
		}
		return out, err
	}}
	err := repo.remove(t.Context(), root, entryOf(alpha, false, true))
	want := `worktree "alpha" is removed, but not all of its files: unlinkat ` + filepath.Join(alpha.Path, "read-only", "stays")
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Remove = %v, want %q", err, want)
	}
	if _, branch := pairLeft(root, alpha); branch {
		t.Error("the branch of a removed worktree is left")
	}
	err = Remove(t.Context(), root, entryOf(beta, false, true))
	if want := ".git/worktrees/beta': Permission denied"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Remove = %v, want %q", err, want)
	}
}

func TestFailedRemoveKeepsOrRestoresTheCheckout(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		fails        []string
		commits      string // the step right before which the branch gets a commit
		writes       string // the step right before which a file comes in
		want         string // %[1]q is the checkout path
		checkoutLeft bool
	}{
		"checkout cannot be removed": {
			fails:        []string{"worktree remove"},
			want:         `remove worktree %[1]q: injected`,
			checkoutLeft: true,
		},
		"file came in": {
			writes: "worktree remove",
			want: "remove worktree %[1]q: git worktree remove %[1]s: exit status 128: " +
				"fatal: '%[1]s' contains modified or untracked files, use --force to delete it",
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
				if tc.writes != "" && strings.HasPrefix(command, tc.writes) {
					return os.WriteFile(filepath.Join(alpha.Path, "late.txt"), nil, 0o644)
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
