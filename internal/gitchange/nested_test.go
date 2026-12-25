package gitchange

import (
	"os"
	"path/filepath"
	"testing"
)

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
	submodule := func(t *testing.T, dir string) {
		add(t, dir)
		commitAll(t, dir)
	}
	drop := func(t *testing.T, dir string) { remove(t, dir, "nested") }
	for _, test := range []struct {
		name   string
		before step
		work   step
		want   []string
	}{
		{name: "over a tracked directory", before: commit("nested/a.txt", "nested/b.txt"), work: nest,
			want: []string{"deleted nested/a.txt +0 -1", "deleted nested/b.txt +0 -1", "added nested/file.txt +1 -0"}},
		{name: "over a tracked file", before: commit("nested"), work: nest, want: []string{"deleted nested +1 -1"}},
		{name: "only in the index, over a tracked file that changed", before: commit("nested"),
			work: func(t *testing.T, dir string) {
				write(t, dir, "nested", "one\ntwo\n")
				git(t, dir, "update-index", "--cacheinfo", "160000,"+git(t, dir, "rev-parse", "HEAD")+",nested")
			},
			want: []string{"modified nested +2 -1"}},
		{name: "added", work: add, want: []string{"added nested +0 -0 dir"}},
		{name: "added and replaced by a file", want: []string{"added nested +1 -0"},
			work: func(t *testing.T, dir string) {
				add(t, dir)
				drop(t, dir)
				write(t, dir, "nested", "a file\n")
			}},
		{name: "added before the run, where git status hides it", work: func(*testing.T, string) {},
			before: func(t *testing.T, dir string) {
				nest(t, dir)
				git(t, dir, "add", "-N", "nested")
				git(t, dir, "config", "diff.ignoreSubmodules", "all")
			}},
		{name: "added before the run and removed by it", before: add, work: drop,
			want: []string{"deleted nested +0 -0 dir dirtyBefore"}},
		{name: "a submodule with a new commit and a changed file", before: submodule,
			work: func(t *testing.T, dir string) {
				write(t, dir, "nested/file.txt", "two\n")
				git(t, filepath.Join(dir, "nested"), "commit", "-q", "-a", "-m", "in the submodule")
				write(t, dir, "nested/file.txt", "three\n")
			}},
		{name: "a submodule deleted", before: submodule, work: drop, want: []string{"deleted nested +0 -0 dir"}},
		{name: "a submodule replaced by a file", before: submodule, want: []string{"modified nested +1 -1"},
			work: func(t *testing.T, dir string) {
				drop(t, dir)
				write(t, dir, "nested", "a file\n")
			}},
		{name: "a submodule deleted before the run and put back empty",
			before: func(t *testing.T, dir string) {
				submodule(t, dir)
				drop(t, dir)
			},
			work: func(t *testing.T, dir string) {
				if err := os.Mkdir(filepath.Join(dir, "nested"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			want: []string{"modified nested +0 -0 dir dirtyBefore"}},
		{name: "a submodule removed before the run, and a file in its place",
			before: func(t *testing.T, dir string) {
				submodule(t, dir)
				git(t, dir, "rm", "-q", "--cached", "nested")
				drop(t, dir)
			},
			work: func(t *testing.T, dir string) { write(t, dir, "nested/new.txt", "new\n") },
			want: []string{"added nested/new.txt +1 -0"}},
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
	symlink(t, root, "dangling/.git", "/nonexistent")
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
