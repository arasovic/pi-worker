package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arasovic/pi-worker/internal/testutil/gitenv"
)

// cancelledPrepare cancels a start of the worktree "one" when leave has added
// what "git worktree add" left. It returns that worktree and the error.
func cancelledPrepare(t *testing.T, root string, leave func(Prepared)) (Prepared, error) {
	t.Helper()
	one := Prepared{Name: "one", Path: filepath.Join(managedDir(root), "one"), Branch: "run/one", Head: gitRun(t, root, "rev-parse", "HEAD")}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	repo := gitWith(func(callCtx context.Context, command string) error {
		switch {
		case strings.HasPrefix(command, "worktree add "):
			leave(one)
			cancel()
			return errors.New("ended")
		case strings.HasPrefix(command, "branch "), command == "worktree list --porcelain":
			if gitenv.CtrlCReaches(callCtx, t) {
				t.Errorf("a Ctrl-C ends git %s", command)
			}
		}
		return nil
	})
	_, err := repo.prepare(ctx, root, one.Name)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Prepare = %v, want context.Canceled", err)
	}
	return one, err
}

func TestCancelledPrepareLeavesNothing(t *testing.T) {
	t.Parallel()
	add := func(t *testing.T, root string, one Prepared) {
		gitRun(t, root, "worktree", "add", "-q", one.Path, one.Branch)
	}
	for name, leave := range map[string]func(t *testing.T, root string, one Prepared){
		"only the branch":    func(*testing.T, string, Prepared) {},
		"the whole worktree": add,
		"a lock on the branch": func(t *testing.T, root string, one Prepared) {
			lock := filepath.Join(root, ".git", "refs", "heads", one.Branch+".lock")
			if err := os.WriteFile(lock, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"a locked record without its directory": func(t *testing.T, root string, one Prepared) {
			add(t, root, one)
			gitRun(t, root, "worktree", "lock", one.Path)
			if err := os.RemoveAll(one.Path); err != nil {
				t.Fatal(err)
			}
		},
		"a program that still writes": func(t *testing.T, root string, one Prepared) {
			add(t, root, one)
			keepWriting(t, one.Path)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Through a link, git spells the paths in another way.
			root := filepath.Join(t.TempDir(), "link")
			if err := os.Symlink(newRepo(t), root); err != nil {
				t.Fatal(err)
			}
			_, err := cancelledPrepare(t, root, func(one Prepared) { leave(t, root, one) })
			if strings.Contains(err.Error(), "remove the unfinished worktree") {
				t.Errorf("Prepare = %v, want nothing left to report", err)
			}
			if left, _ := filepath.Glob(filepath.Join(managedDir(root), "[^.]*")); len(left) != 0 {
				t.Errorf("managed directory = %v, want no worktree", left)
			}
			if entries := mustList(t, root); len(entries) != 0 {
				t.Errorf("List = %+v, want none", entries)
			}
			mustPrepare(t, root, "one")
		})
	}
}

// keepWriting makes files in the directory, which can be renamed meanwhile. It
// goes on for a while after the first of them is deleted.
func keepWriting(t *testing.T, path string) {
	dir, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	t.Cleanup(func() { <-stopped; dir.Close() })
	go func() {
		defer close(stopped)
		for i, more := 0, 2000; more > 0 && i < 100_000; i++ {
			if dir.WriteFile(fmt.Sprint(i), nil, 0o600) != nil {
				return // the directory is gone
			}
			if _, err := dir.Stat("0"); err != nil {
				more--
			}
		}
	}()
}

func TestCancelledPrepareReportsWhatStays(t *testing.T) {
	t.Parallel()
	t.Run("files that cannot be deleted", func(t *testing.T) {
		t.Parallel()
		if os.Geteuid() == 0 {
			t.Skip("root deletes them")
		}
		root := newRepo(t)
		one, err := cancelledPrepare(t, root, func(one Prepared) {
			gitRun(t, root, "worktree", "add", "-q", one.Path, one.Branch)
			if err := os.Chmod(one.Path, 0o500); err != nil {
				t.Fatal(err)
			}
		})
		trash, _ := filepath.Glob(one.Path + ".discarded-*")
		if len(trash) != 1 || !strings.Contains(err.Error(), trash[0]) {
			t.Fatalf("Prepare = %v, left %v, want the directory named", err, trash)
		}
		t.Cleanup(func() { os.Chmod(trash[0], 0o700) })
		mustPrepare(t, root, "one")
		mustList(t, root)
	})
	t.Run("a commit of a hook", func(t *testing.T) {
		t.Parallel()
		root := newRepo(t)
		commit := ""
		one, err := cancelledPrepare(t, root, func(one Prepared) {
			gitRun(t, root, "worktree", "add", "-q", one.Path, one.Branch)
			gitRun(t, one.Path, "commit", "-q", "--allow-empty", "-m", "by a hook")
			commit = gitRun(t, one.Path, "rev-parse", "HEAD")
		})
		if !strings.Contains(err.Error(), one.Branch) {
			t.Errorf("Prepare = %v, want the branch named", err)
		}
		if got := gitRun(t, root, "rev-parse", one.Branch); got != commit {
			t.Errorf("branch = %q, want the commit %q", got, commit)
		}
	})
}

// Of two starts with one name, the one that is refused must not clean up after
// the other. With a git directory of its own, a repository has managed worktrees
// in every checkout, and only the branches are shared.
func TestRefusedPrepareKeepsTheWorktreeOfTheOther(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	gitRun(t, root, "init", "-q", "--separate-git-dir="+filepath.Join(physicalTempDir(t), "repository.git"))
	linked := root + "-linked"
	gitRun(t, root, "worktree", "add", "-q", "-b", "feature", linked)
	for name, cwd := range map[string]string{"in-one-checkout": root, "in-two": linked} {
		var other Prepared
		repo := gitWith(func(_ context.Context, command string) error {
			if command == "rev-parse --verify --quiet HEAD" {
				other = mustPrepare(t, cwd, name)
			}
			return nil
		})
		if _, err := repo.prepare(t.Context(), root, name); !IsRefusal(err) || !strings.Contains(err.Error(), "already exists") {
			t.Errorf("Prepare %s = %v, want a refusal", name, err)
		}
		requirePair(t, cwd, other)
	}
}
