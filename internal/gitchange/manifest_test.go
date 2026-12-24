package gitchange

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestManifestOfACleanStart(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	write(t, dir, "gone.txt", "gone\n")
	write(t, dir, "open.txt", "one\n")
	write(t, dir, "logo.bin", "\x89PNG\x00")
	write(t, dir, "icon.bin", "\x89PNG\x00")
	write(t, dir, "unstaged.txt", "kept\n")
	commitAll(t, dir)
	start := git(t, dir, "rev-parse", "HEAD")

	report := measure(t, dir, nil, func() {
		write(t, dir, "file.txt", "one\ntwo\nthree\n")
		write(t, dir, "committed.txt", "x\ny\nz\n")
		commitAll(t, dir) // the base stays the commit the run started from
		remove(t, dir, "gone.txt")
		remove(t, dir, "icon.bin")
		write(t, dir, "logo.bin", "\xff\x00PNG")
		write(t, dir, "open.txt", "two")
		git(t, dir, "rm", "-q", "--cached", "unstaged.txt")
		write(t, dir, "new.txt", "alpha\nbeta\n")
		write(t, dir, "empty.txt", "")
		write(t, dir, "blob.bin", "\x00\x01\xff\x00")
		write(t, dir, "cr.txt", "ends\r")
		write(t, dir, "spaced file.txt", "a\n")
		write(t, dir, "café_naïve.txt", "ü\n")
		if err := os.Symlink("target", filepath.Join(dir, "link.txt")); err != nil {
			t.Fatal(err)
		}
	})

	wantFiles(t, report.Changes,
		"added committed.txt +3 -0",
		"modified file.txt +2 -0",
		"added new.txt +2 -0",
		"modified open.txt +1 -1 noFinalNewline",
		"modified unstaged.txt +1 -1", // deleted from the index and untracked
		"added café_naïve.txt +1 -0",
		"added cr.txt +1 -0 noFinalNewline",
		"deleted gone.txt +0 -1",
		"added link.txt +1 -0", // a symlink's missing newline is not reported
		"added spaced file.txt +1 -0",
		"added blob.bin +0 -0 binary",
		"added empty.txt +0 -0",
		"deleted icon.bin +0 -0 binary",
		"modified logo.bin +0 -0 binary",
	)
	if report.Git == nil || report.Git.Before.Head != start || report.Git.After.Head != git(t, dir, "rev-parse", "HEAD") {
		t.Errorf("git = %+v, want the run's commit on top of %s", report.Git, start)
	}
}

func TestDirtyStartListsOnlyWhatMoved(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	for _, path := range []string{"untouched", "more", "reverted", "restored", "samesize", "mode", "gone", "back", "a"} {
		write(t, dir, path+".txt", "one\n")
	}
	copyRepo(t, filepath.Join(dir, "sub"))
	git(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+git(t, dir, "rev-parse", "HEAD")+",sub")
	git(t, dir, "add", "--", "*.txt")
	git(t, dir, "commit", "-q", "-m", "files and a submodule")

	write(t, dir, "untouched.txt", "dirty\n")
	write(t, dir, "stray.txt", "untracked\n")
	write(t, dir, "sub/file.txt", "dirty\n")
	write(t, dir, "more.txt", "alpha\n")
	write(t, dir, "reverted.txt", "two\nthree\n")
	write(t, dir, "restored.txt", "dirty\n")
	write(t, dir, "stray-restored.txt", "dirty\n")
	write(t, dir, "samesize.txt", "dirty\n")
	write(t, dir, "stray-samesize.txt", "dirty\n")
	write(t, dir, "mode.txt", "two\n")
	remove(t, dir, "gone.txt")
	remove(t, dir, "back.txt")
	write(t, dir, "stray-gone.txt", "untracked\n")
	git(t, dir, "mv", "a.txt", "b.txt")

	report := measure(t, dir, [][]string{{"declared.txt"}}, func() {
		git(t, filepath.Join(dir, "sub"), "commit", "-q", "-a", "-m", "in the submodule")
		write(t, dir, "more.txt", "alpha\nbeta\n")
		write(t, dir, "reverted.txt", "one\n")
		rewrite(t, dir, "restored.txt", "dirty\n")
		rewrite(t, dir, "stray-restored.txt", "dirty\n")
		rewrite(t, dir, "samesize.txt", "clean\n") // only the content hash can tell
		rewrite(t, dir, "stray-samesize.txt", "clean\n")
		if err := os.Chmod(filepath.Join(dir, "mode.txt"), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, dir, "back.txt", "one\n")
		remove(t, dir, "stray-gone.txt")
		write(t, dir, "a.txt", "one\n")
		git(t, dir, "add", "a.txt")
	})

	wantFiles(t, report.Changes,
		"modified more.txt +2 -1 dirtyBefore",
		"modified mode.txt +1 -1 dirtyBefore",
		"modified samesize.txt +1 -1 dirtyBefore",
		"added stray-samesize.txt +1 -0 dirtyBefore",
		"modified a.txt +0 -0 dirtyBefore",
		"modified back.txt +0 -0 dirtyBefore",
		"modified reverted.txt +0 -0 dirtyBefore",
		"deleted stray-gone.txt +0 -0 dirtyBefore",
	)
	wantUndeclared(t, report,
		"a.txt", "back.txt", "mode.txt", "more.txt", "reverted.txt", "samesize.txt", "stray-gone.txt", "stray-samesize.txt")
	if report.Git != nil {
		t.Errorf("git = %+v, want nil when only the files moved", report.Git)
	}
}

// With nothing but untracked files, a status that hides them would read clean
// and the run would be charged with them.
func TestUntrackedOnlyStartIsRecorded(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	git(t, dir, "config", "status.showUntrackedFiles", "no")
	write(t, dir, "sub/stray.txt", "untracked\n")

	report := measure(t, filepath.Join(dir, "sub"), [][]string{{}}, func() {})

	wantFiles(t, report.Changes)
	wantUndeclared(t, report)
}

func TestRunFromASubdirectory(t *testing.T) {
	t.Parallel()
	repo := newRepo(t)
	write(t, repo, "sub/inside.txt", "one\n")
	commitAll(t, repo)
	write(t, repo, "file.txt", "dirty\n")

	report := measure(t, filepath.Join(repo, "sub"), [][]string{{"file.txt", "inside.txt"}}, func() {
		write(t, repo, "file.txt", "one\ntwo\n")
		write(t, repo, "outside.txt", "new")
		write(t, repo, "sub/file.txt", "new\n")
		write(t, repo, "sub/inside.txt", "one\ntwo\n")
	})

	// Paths are root-relative. Declarations are relative to the subdirectory.
	wantFiles(t, report.Changes,
		"modified file.txt +1 -0 dirtyBefore",
		"added outside.txt +1 -0 noFinalNewline",
		"added sub/file.txt +1 -0",
		"modified sub/inside.txt +1 -0",
	)
	wantUndeclared(t, report, "file.txt", "outside.txt")
}

func TestWorkspaceSpelledInAnotherCase(t *testing.T) {
	t.Parallel()
	for name, respell := range map[string]func(repo string) string{
		"root":         strings.ToUpper,
		"subdirectory": func(repo string) string { return filepath.Join(repo, "SUB") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := newRepo(t)
			write(t, repo, "sub/.keep", "")
			commitAll(t, repo)
			workspace := respell(repo)
			if _, err := os.Stat(workspace); err != nil {
				t.Skip("filesystem is case-sensitive")
			}

			report := measure(t, workspace, [][]string{{"new.txt"}}, func() {
				write(t, workspace, "new.txt", "new\n")
			})

			wantUndeclared(t, report)
		})
	}
}

func TestTrackedFileReplacedByADirectory(t *testing.T) {
	t.Parallel()
	const root = "deleted replaced +0 -1 dirtyBefore"
	for _, test := range []struct {
		name string
		old  string // untracked child present before the run
		work func(t *testing.T, dir string)
		want []string
	}{
		{name: "left alone", old: "child.txt", work: func(*testing.T, string) {}},
		{name: "child rewritten", old: "child.txt",
			work: func(t *testing.T, dir string) { write(t, dir, "replaced/child.txt", "after\n") },
			want: []string{root, "added replaced/child.txt +1 -0 dirtyBefore"}},
		{name: "child added", old: "old.txt",
			work: func(t *testing.T, dir string) { write(t, dir, "replaced/new.txt", "new\n") },
			want: []string{root, "added replaced/new.txt +1 -0"}},
		{name: "child removed", old: "child.txt",
			work: func(t *testing.T, dir string) { remove(t, dir, "replaced/child.txt") },
			want: []string{root, "deleted replaced/child.txt +0 -0 dirtyBefore"}},
		{name: "empty directory becomes a repository",
			work: func(t *testing.T, dir string) { copyRepo(t, filepath.Join(dir, "replaced")) },
			want: []string{"deleted replaced +1 -1 dirtyBefore"}},
		{name: "empty directory becomes the file again",
			work: func(t *testing.T, dir string) {
				remove(t, dir, "replaced")
				write(t, dir, "replaced", "tracked\n")
			},
			want: []string{"modified replaced +0 -0 dirtyBefore"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			dir := newRepo(t)
			write(t, dir, "replaced", "tracked\n")
			commitAll(t, dir)
			remove(t, dir, "replaced")
			if err := os.Mkdir(filepath.Join(dir, "replaced"), 0o755); err != nil {
				t.Fatal(err)
			}
			if test.old != "" {
				write(t, dir, "replaced/"+test.old, "before\n")
			}

			report := measure(t, dir, nil, func() { test.work(t, dir) })

			wantFiles(t, report.Changes, test.want...)
		})
	}
}

// git lists an untracked repository as one entry, so what changed inside it
// cannot be known. A partial manifest would read as complete.
func TestNestedRepositoryOmitsTheManifest(t *testing.T) {
	t.Parallel()
	create := func(t *testing.T, dir string) {
		copyRepo(t, filepath.Join(dir, "nested"))
		write(t, dir, "ordinary.txt", "ordinary\n")
	}
	claim := []string{"ordinary.txt", "nested"}
	for _, test := range []struct {
		name    string
		existed bool
		claims  [][]string
		work    func(t *testing.T, dir string)
	}{
		{name: "created by the only task", claims: [][]string{claim}, work: create},
		{name: "created by one of two tasks", claims: [][]string{claim, {}}, work: create},
		{name: "there before and deleted by the run", existed: true, claims: [][]string{claim},
			work: func(t *testing.T, dir string) { remove(t, dir, "nested") }},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			dir := newRepo(t)
			if test.existed {
				copyRepo(t, filepath.Join(dir, "nested"))
			}

			report := measure(t, dir, test.claims, func() { test.work(t, dir) })

			wantOmitted(t, report, reasonMeasurementFail, `nested repository "nested" cannot be measured`)
		})
	}
}

// git looks into a repository where the index has paths in it, and tracks one
// that was added as a single entry. Either way it is measured.
func TestNestedRepositoryInTheIndex(t *testing.T) {
	t.Parallel()
	type step = func(t *testing.T, dir string)
	commit := func(paths ...string) step {
		return func(t *testing.T, dir string) {
			for _, path := range paths {
				write(t, dir, path, "tracked\n")
			}
			commitAll(t, dir)
		}
	}
	nest := func(t *testing.T, dir string) {
		remove(t, dir, "nested")
		copyRepo(t, filepath.Join(dir, "nested"))
	}
	add := func(t *testing.T, dir string) {
		nest(t, dir)
		git(t, dir, "add", "nested")
	}
	for _, test := range []struct {
		name   string
		before step
		work   step
		want   []string
	}{
		{name: "over a tracked directory", before: commit("nested/a.txt", "nested/b.txt"), work: nest,
			want: []string{"deleted nested/a.txt +0 -1", "deleted nested/b.txt +0 -1", "added nested/file.txt +1 -0"}},
		{name: "over a tracked file", before: commit("nested"), work: nest, want: []string{"deleted nested +1 -1"}},
		{name: "added", work: add, want: []string{"added nested +0 -0 dir"}},
		{name: "added and replaced by a file", want: []string{"added nested +1 -0"},
			work: func(t *testing.T, dir string) {
				add(t, dir)
				remove(t, dir, "nested")
				write(t, dir, "nested", "a file\n")
			}},
		{name: "added before the run, where git status hides it", work: func(*testing.T, string) {},
			before: func(t *testing.T, dir string) {
				nest(t, dir)
				git(t, dir, "add", "-N", "nested")
				git(t, dir, "config", "diff.ignoreSubmodules", "all")
			}},
		{name: "added before the run and removed by it", before: add,
			work: func(t *testing.T, dir string) { remove(t, dir, "nested") },
			want: []string{"deleted nested +0 -0 dir dirtyBefore"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			dir := newRepo(t)
			if test.before != nil {
				test.before(t, dir)
			}

			report := measure(t, dir, [][]string{{"nested"}}, func() { test.work(t, dir) })

			wantFiles(t, report.Changes, test.want...)
			wantUndeclared(t, report)
		})
	}
}

func TestRejectCollapsedNestedRepositories(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, dir := range []string{"plain/.git", "ordinary", "deep/nested/.git", "dangling"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("/nonexistent", filepath.Join(root, "dangling/.git")); err != nil {
		t.Fatal(err)
	}
	for listed, rejected := range map[string]bool{
		"plain":        false, // no trailing slash, so not a directory entry
		"ordinary/":    false,
		"deep/nested/": true,
		"dangling/":    true,
	} {
		if err := rejectCollapsedNestedRepositories(root, []string{listed}); (err != nil) != rejected {
			t.Errorf("listed %q: error = %v, want rejected %v", listed, err, rejected)
		}
	}
}

func TestManifestCap(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	tracked := []string{"t0.txt", "t1.txt", "t2.txt"}
	for _, path := range tracked {
		write(t, dir, path, "one\n")
	}
	commitAll(t, dir)

	report := measure(t, dir, [][]string{{"u"}}, func() {
		for _, path := range tracked {
			write(t, dir, path, "two\n")
		}
		for i := range maxChangeFiles {
			write(t, dir, fmt.Sprintf("u/%03d.txt", i), "line\n")
		}
		// Past the cap an untracked file is counted and never read.
		for _, path := range []string{"z0.txt", "z1.txt", "z2.txt"} {
			write(t, dir, path, strings.Repeat("large\n", 100))
		}
	})

	want := []string{"modified t0.txt +1 -1", "modified t1.txt +1 -1", "modified t2.txt +1 -1"}
	for i := range maxChangeFiles - len(want) {
		want = append(want, fmt.Sprintf("added u/%03d.txt +1 -0", i))
	}
	changes := report.Changes
	if changes.TotalFiles != maxChangeFiles+6 || !changes.Truncated {
		t.Errorf("total = %d, truncated = %v, want %d and true", changes.TotalFiles, changes.Truncated, maxChangeFiles+6)
	}
	if got := fileLines(changes); !slices.Equal(got, want) {
		t.Errorf("files:\n got %q\nwant %q", got, want)
	}
	wantUndeclared(t, report, "t0.txt", "t1.txt", "t2.txt", "z0.txt", "z1.txt", "z2.txt")
}
