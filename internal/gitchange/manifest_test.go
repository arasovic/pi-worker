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
	write(t, dir, "folder/a.txt", "gone\n")
	write(t, dir, "open.txt", "one\n")
	write(t, dir, "logo.bin", "\x89PNG\x00")
	write(t, dir, "icon.bin", "\x89PNG\x00")
	write(t, dir, "unstaged.txt", "kept\n")
	write(t, dir, "pkg/moved/deep/b.txt", "kept")
	commitAll(t, dir)
	start := git(t, dir, "rev-parse", "HEAD")

	report := measure(t, dir, nil, func() {
		write(t, dir, "file.txt", "one\ntwo\nthree\n")
		write(t, dir, "committed.txt", "x\ny\nz\n")
		commitAll(t, dir) // the base stays the commit the run started from
		remove(t, dir, "gone.txt")
		remove(t, dir, "icon.bin")
		remove(t, dir, "folder")
		write(t, dir, "folder", "now a file\n")
		write(t, dir, "logo.bin", "\xff\x00PNG")
		write(t, dir, "open.txt", "two")
		git(t, dir, "rm", "-q", "--cached", "unstaged.txt")
		write(t, dir, "new.txt", "alpha\nbeta\n")
		write(t, dir, "empty.txt", "")
		write(t, dir, "blob.bin", "\x00\x01\xff\x00")
		write(t, dir, "cr.txt", "ends\r")
		write(t, dir, "spaced file.txt", "a\n")
		write(t, dir, "café_naïve.txt", "ü\n")
		write(t, dir, "-", "alpha\nbeta\n")
		symlink(t, dir, "link.txt", "two\nlines")
		git(t, dir, "mv", "pkg/moved", "real")
		symlink(t, dir, "pkg/moved", "../real")
	})

	wantFiles(t, report.Changes,
		"added committed.txt +3 -0",
		"added - +2 -0",
		"modified file.txt +2 -0",
		"added link.txt +2 -0", // a symlink's missing newline is not reported
		"added new.txt +2 -0",
		"modified open.txt +1 -1 noFinalNewline",
		"modified unstaged.txt +1 -1", // deleted from the index and untracked
		"added café_naïve.txt +1 -0",
		"added cr.txt +1 -0 noFinalNewline",
		"added folder +1 -0",
		"deleted folder/a.txt +0 -1",
		"deleted gone.txt +0 -1",
		"added pkg/moved +1 -0",
		"deleted pkg/moved/deep/b.txt +0 -1", // for git nothing is behind a symlink
		"added real/deep/b.txt +1 -0 noFinalNewline",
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

// Each path differs from the commit before the run, and the manifest lists the
// ones that the run changed. The strays are untracked, and the commit has every
// other path with the content "one".
func TestDirtyStartListsOnlyWhatMoved(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	type step = func(path string)
	leave := func(string) {}
	drop := func(path string) { remove(t, dir, path) }
	file := func(content string, mode os.FileMode) step {
		return func(path string) {
			remove(t, dir, path)
			write(t, dir, path, content)
			chmod(t, dir, path, mode)
		}
	}
	sameTime := func(content string) step { return func(path string) { rewrite(t, dir, path, content) } }
	link := func(target string) step {
		return func(path string) {
			remove(t, dir, path)
			symlink(t, dir, path, target)
		}
	}
	rename := func(path string) { git(t, dir, "mv", path, "new-name.txt") }
	unstage := func(path string) {
		write(t, dir, path, "dirty\n")
		git(t, dir, "rm", "-q", "--cached", path)
	}
	addOne := func(path string) {
		write(t, dir, path, "one\n")
		git(t, dir, "add", path)
	}
	rows := []struct {
		path        string
		before, run step
		want        string
	}{
		{"untouched.txt", file("dirty\n", 0o644), leave, ""},
		{"stray.txt", file("dirty\n", 0o644), leave, ""},
		{"gone.txt", drop, leave, ""},
		{"restored.txt", file("dirty\n", 0o644), file("dirty\n", 0o644), ""},
		{"group-mode.txt", file("dirty\n", 0o644), file("dirty\n", 0o674), ""},
		{"stray-link-restored", link("old"), link("old"), ""},

		// The manifest has these, in this order.
		{"more.txt", file("alpha\n", 0o644), file("alpha\nbeta\n", 0o644), "modified more.txt +2 -1 dirtyBefore"},
		{"owner-mode.txt", file("dirty\n", 0o755), file("dirty\n", 0o655), "modified owner-mode.txt +1 -1 dirtyBefore"},
		{"samesize.txt", file("dirty\n", 0o644), sameTime("clean\n"), "modified samesize.txt +1 -1 dirtyBefore"},
		{"stray-link", link("old"), link("new"), "added stray-link +1 -0 dirtyBefore"},
		{"stray-link-text", link("old"), file("old", 0o755), "added stray-link-text +1 -0 dirtyBefore noFinalNewline"},
		{"stray-samesize.txt", file("dirty\n", 0o644), sameTime("clean\n"), "added stray-samesize.txt +1 -0 dirtyBefore"},
		{"back.txt", drop, file("one\n", 0o644), "modified back.txt +0 -0 dirtyBefore"},
		{"renamed.txt", rename, addOne, "modified renamed.txt +0 -0 dirtyBefore"},
		{"reverted.txt", file("two\nthree\n", 0o644), file("one\n", 0o644), "modified reverted.txt +0 -0 dirtyBefore"},
		{"stray-gone.txt", file("dirty\n", 0o644), drop, "deleted stray-gone.txt +0 -0 dirtyBefore"},
		{"unstaged.txt", unstage, addOne, "modified unstaged.txt +0 -0 dirtyBefore"},
	}
	for _, row := range rows {
		if !strings.HasPrefix(row.path, "stray") {
			write(t, dir, row.path, "one\n")
		}
	}
	commitAll(t, dir)
	var want, undeclared []string
	for _, row := range rows {
		row.before(row.path)
		if row.want != "" {
			want = append(want, row.want)
			undeclared = append(undeclared, row.path)
		}
	}
	slices.Sort(undeclared)

	report := measure(t, dir, [][]string{{}}, func() {
		for _, row := range rows {
			row.run(row.path)
		}
	})

	wantFiles(t, report.Changes, want...)
	wantUndeclared(t, report, undeclared...)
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

// Paths are relative to the root. Declarations are relative to the directory the
// run started in, also when that directory is gone or leads somewhere else.
func TestRunFromASubdirectory(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name       string
		work       func(t *testing.T, repo string)
		files      []string
		undeclared []string
	}{
		{name: "it stays",
			work: func(t *testing.T, repo string) {
				write(t, repo, "file.txt", "one\ntwo\n")
				write(t, repo, "outside.txt", "new")
				write(t, repo, "sub/file.txt", "new\n")
				write(t, repo, "sub/inside.txt", "one\ntwo\n")
			},
			files: []string{
				"modified file.txt +1 -0 dirtyBefore",
				"added outside.txt +1 -0 noFinalNewline",
				"added sub/file.txt +1 -0",
				"modified sub/inside.txt +1 -0",
			},
			undeclared: []string{"file.txt", "outside.txt"}},
		{name: "the run renames it and commits",
			work: func(t *testing.T, repo string) {
				git(t, repo, "mv", "sub", "renamed")
				commitAll(t, repo)
			},
			files:      []string{"added renamed/inside.txt +1 -0", "deleted sub/inside.txt +0 -1"},
			undeclared: []string{"renamed/inside.txt"}},
		{name: "the run links it to another checkout",
			work: func(t *testing.T, repo string) {
				checkout := filepath.Join(t.TempDir(), "checkout")
				git(t, repo, "worktree", "add", checkout)
				remove(t, repo, "sub")
				symlink(t, repo, "sub", filepath.Join(checkout, "sub"))
			},
			files:      []string{"added sub +1 -0", "deleted sub/inside.txt +0 -1"},
			undeclared: []string{"sub"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			repo := newRepo(t)
			write(t, repo, "sub/inside.txt", "one\n")
			commitAll(t, repo)
			write(t, repo, "file.txt", "dirty\n")
			start := git(t, repo, "rev-parse", "HEAD")

			report := measure(t, filepath.Join(repo, "sub"), [][]string{{"file.txt", "inside.txt"}},
				func() { test.work(t, repo) })

			wantFiles(t, report.Changes, test.files...)
			wantUndeclared(t, report, test.undeclared...)
			if committed := git(t, repo, "rev-parse", "HEAD") != start; (report.Git != nil) != committed {
				t.Errorf("git = %+v, want a change: %v", report.Git, committed)
			}
		})
	}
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

// The file was gone before the run, and what is in the directory is listed on
// its own.
func TestTrackedFileReplacedByADirectory(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		work func(t *testing.T, dir string)
		want []string
	}{
		{name: "a file in it changes",
			work: func(t *testing.T, dir string) { write(t, dir, "replaced/child.txt", "after\n") },
			want: []string{"added replaced/child.txt +1 -0 dirtyBefore"}},
		{name: "it becomes a repository without a commit",
			work: func(t *testing.T, dir string) { git(t, dir, "init", "-q", "replaced") },
			want: []string{"deleted replaced +0 -1 dirtyBefore"}},
		{name: "it becomes the file again",
			work: func(t *testing.T, dir string) {
				remove(t, dir, "replaced")
				write(t, dir, "replaced", "tracked\n")
			},
			want: []string{"modified replaced +0 -0 dirtyBefore", "deleted replaced/child.txt +0 -0 dirtyBefore"}},
		{name: "it moves and leaves a symlink",
			work: func(t *testing.T, dir string) {
				write(t, dir, "real/child.txt", "before\n")
				remove(t, dir, "replaced")
				symlink(t, dir, "replaced", "real")
			},
			want: []string{"modified replaced +1 -1 dirtyBefore", "added real/child.txt +1 -0", "deleted replaced/child.txt +0 -0 dirtyBefore"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			dir := newRepo(t)
			write(t, dir, "replaced", "tracked\n")
			commitAll(t, dir)
			remove(t, dir, "replaced")
			write(t, dir, "replaced/child.txt", "before\n")

			report := measure(t, dir, nil, func() { test.work(t, dir) })

			wantFiles(t, report.Changes, test.want...)
		})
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
