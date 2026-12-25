package worktree

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The linked worktree is one commit ahead of the main one, so only the caller's
// HEAD contains the second commit.
func TestLinkedWorktreeUsesTheMainRootAndTheCallersHead(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	gitRun(t, root, "commit", "-q", "--allow-empty", "-m", "second")
	head := gitRun(t, root, "rev-parse", "HEAD")
	gitRun(t, root, "reset", "-q", "--hard", "HEAD~1")
	linked := root + "-linked"
	gitRun(t, root, "worktree", "add", "-q", linked, head)

	alpha := mustPrepare(t, linked, "alpha")
	bravo := mustPrepare(t, linked, "bravo")

	if want := filepath.Join(managedDir(root), "alpha"); alpha.Path != want || alpha.Head != head {
		t.Errorf("Prepare = %+v, want path %q at head %q", alpha, want, head)
	}
	if got := gitRun(t, alpha.Path, "rev-parse", "HEAD"); got != head {
		t.Errorf("checkout HEAD = %q, want %q", got, head)
	}
	if _, err := os.Lstat(filepath.Join(linked, ".pi-worker")); !os.IsNotExist(err) {
		t.Errorf("managed directory inside the linked worktree: %v", err)
	}
	for cwd, merged := range map[string]bool{linked: true, root: false} {
		want := []Entry{entryOf(alpha, false, merged), entryOf(bravo, false, merged)}
		if got := mustList(t, cwd); !slices.Equal(got, want) {
			t.Errorf("List from %s = %+v, want %+v", cwd, got, want)
		}
	}
	// RemoveUntouched does not ask for Merged, which is false seen from root.
	for cwd, prepared := range map[string]Prepared{linked: alpha, root: bravo} {
		if err := RemoveUntouched(t.Context(), cwd, prepared); err != nil {
			t.Errorf("RemoveUntouched from %s: %v", cwd, err)
		}
		requireGone(t, root, prepared)
	}
}

// git tells a hook of git commit which repository and which index the commit
// uses. Both stay as they are, wherever the hook goes.
func TestAHookLeavesItsCommitAlone(t *testing.T) {
	for name, tc := range map[string]struct{ linked, leaves bool }{
		"in the main worktree":            {},
		"in a linked worktree":            {linked: true},
		"that goes to another repository": {linked: true, leaves: true},
	} {
		t.Run(name, func(t *testing.T) {
			root := newRepo(t)
			committed, hook := root, map[string]string{"GIT_INDEX_FILE": ".git/index"}
			if tc.linked {
				committed = root + "-linked"
				gitRun(t, root, "worktree", "add", "-q", "-b", "feature", committed)
				gitDir := gitRun(t, committed, "rev-parse", "--absolute-git-dir")
				hook = map[string]string{"GIT_DIR": gitDir, "GIT_INDEX_FILE": filepath.Join(gitDir, "index")}
			}
			if err := os.WriteFile(filepath.Join(committed, "staged.txt"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			gitRun(t, committed, "add", "staged.txt")
			cwd := committed
			if tc.leaves {
				root = newRepo(t)
				cwd = root
			}
			for variable, value := range hook {
				t.Setenv(variable, value)
			}

			mustPrepare(t, cwd, "probe")
			probe := Entry{Name: "probe", Path: filepath.Join(managedDir(root), "probe"), Branch: "run/probe", Merged: true}
			if got := mustList(t, cwd); !slices.Equal(got, []Entry{probe}) {
				t.Errorf("List = %+v, want %+v", got, probe)
			}
			if err := Remove(t.Context(), cwd, probe); err != nil {
				t.Errorf("Remove: %v", err)
			}
			if got := gitRun(t, committed, "status", "--porcelain"); got != "A  staged.txt" {
				t.Errorf("status of the commit = %q, want the staged file", got)
			}
		})
	}
}

// In these layouts the common git directory does not name the main worktree.
func TestPrepareStaysInAWorkTree(t *testing.T) {
	t.Parallel()
	externalGitDir := func(t *testing.T, name string) string {
		root := newRepo(t)
		storage := filepath.Join(physicalTempDir(t), name)
		gitRun(t, root, "init", "-q", "--separate-git-dir="+storage)
		return root
	}
	for name, layout := range map[string]func(t *testing.T) (cwd string){
		"submodule": func(t *testing.T) string {
			root := newRepo(t)
			gitRun(t, root, "-c", "protocol.file.allow=always", "submodule", "add", "-q", newRepo(t), "sub")
			return filepath.Join(root, "sub")
		},
		// Named .git, which looks most like a repository root (#453).
		"external git directory": func(t *testing.T) string { return externalGitDir(t, ".git") },
		"linked worktree of an external git directory": func(t *testing.T) string {
			root := externalGitDir(t, "repository.git")
			gitRun(t, root, "worktree", "add", "-q", "-b", "feature", root+"-linked")
			return root + "-linked"
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cwd := layout(t)
			got := mustPrepare(t, cwd, "probe")
			if want := filepath.Join(managedDir(cwd), "probe"); got.Path != want {
				t.Errorf("Path = %q, want %q", got.Path, want)
			}
			if _, err := os.Stat(filepath.Join(got.Path, "file.txt")); err != nil {
				t.Errorf("checkout: %v", err)
			}
		})
	}
}

// Prepare records the caller's spelling and git reports the physical one, so
// removal must compare directories, not strings (#241).
func TestRepositoryReachedThroughASymlink(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	link := root + "-link"
	if err := os.Symlink(root, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	alpha := mustPrepare(t, link, "alpha")
	beta := mustPrepare(t, link, "beta")
	if want := filepath.Join(managedDir(link), "alpha"); alpha.Path != want {
		t.Errorf("Path = %q, want the caller's spelling %q", alpha.Path, want)
	}
	if got := mustList(t, link); len(got) != 2 || got[0].Path == alpha.Path {
		t.Fatalf("List = %+v, want two entries in the physical spelling", got)
	}
	if err := RemoveUntouched(t.Context(), root, alpha); err != nil {
		t.Errorf("RemoveUntouched from the physical root: %v", err)
	}
	if err := Remove(t.Context(), link, entryOf(beta, false, true)); err != nil {
		t.Errorf("Remove through the link: %v", err)
	}
	requireGone(t, root, alpha)
	requireGone(t, root, beta)
}

func TestRepositoryReachedInAnotherCase(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	probe := mustPrepare(t, root, "probe")
	other := filepath.Join(filepath.Dir(root), strings.ToUpper(filepath.Base(root)))
	if !sameDir(other, statIfExists(root)) {
		t.Skip("needs a case-insensitive filesystem")
	}
	if got, want := mustList(t, other), []Entry{entryOf(probe, false, true)}; !slices.Equal(got, want) {
		t.Errorf("List from %q = %+v, want %+v", other, got, want)
	}
}
