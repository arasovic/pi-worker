package gitchange

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// An empty diff proves nothing when git was told to look less closely, or when
// what it ignores moved during the run.
func TestChangesGitCouldHideOmitTheManifest(t *testing.T) {
	t.Parallel()
	const exclude = ".git/info/exclude"
	rewriteTracked := func(t *testing.T, dir string) { write(t, dir, "file.txt", "rewritten\n") }
	hide := func(t *testing.T, dir string) { write(t, dir, "hidden.txt", "hidden\n") }
	// excludes points core.excludesFile at a new file inside .git.
	excludes := func(t *testing.T, dir, name, rules string) {
		write(t, dir, ".git/"+name, rules)
		git(t, dir, "config", "core.excludesFile", filepath.Join(dir, ".git", name))
	}
	type step = func(t *testing.T, dir string)
	// newRules adds a rule file next to a file that it hides.
	newRules := func(path, rules string) []step {
		return []step{func(t *testing.T, dir string) {
			write(t, dir, path, rules)
			write(t, dir, filepath.Join(filepath.Dir(path), "hidden.dat"), "hidden\n")
		}}
	}
	gitStep := func(args ...string) step {
		return func(t *testing.T, dir string) { git(t, dir, args...) }
	}
	skipWorktree := gitStep("update-index", "--skip-worktree", "--", "file.txt")
	trustCtimeOff := gitStep("config", "core.trustctime", "false")
	fileModeOff := gitStep("config", "core.fileMode", "false")
	const skipWorktreeSet = `"file.txt" is marked skip-worktree`

	for _, test := range []struct {
		name   string
		cause  string
		before step
		run    []step
		ctime  bool // needs the change time, which is read on darwin and linux
	}{
		{name: "skip-worktree already set", cause: skipWorktreeSet, before: skipWorktree},
		{name: "assume-unchanged already set", cause: `"file.txt" is marked assume-unchanged`,
			before: gitStep("update-index", "--assume-unchanged", "--", "file.txt")},
		{name: "trustctime already off", cause: "core.trustctime is false", before: trustCtimeOff},
		{name: "fileMode already off", cause: "core.fileMode is false", before: fileModeOff},
		// What was dirty before the run was listed while git still hid changes.
		{name: "fileMode off until the run", cause: "core.fileMode is false", before: fileModeOff,
			run: []step{gitStep("config", "core.fileMode", "true")}},
		{name: "skip-worktree set", cause: skipWorktreeSet, run: []step{skipWorktree, rewriteTracked}},
		{name: "trustctime turned off", cause: "core.trustctime is false", run: []step{trustCtimeOff, rewriteTracked}},
		{name: "fileMode turned off", cause: "core.fileMode is false", run: []step{fileModeOff, rewriteTracked}},
		{name: "info/exclude rewritten", cause: "info/exclude changed during the run", run: []step{
			func(t *testing.T, dir string) { write(t, dir, exclude, "hidden.txt\n") }, hide}},
		{name: "info/exclude rewritten at the same size and time", cause: "info/exclude changed during the run", ctime: true,
			before: func(t *testing.T, dir string) { write(t, dir, exclude, "aaaaaa.tmp\n") },
			run:    []step{func(t *testing.T, dir string) { rewrite(t, dir, exclude, "hidden.txt\n") }, hide}},
		{name: "excludesFile pointed elsewhere", cause: "core.excludesFile changed during the run",
			before: func(t *testing.T, dir string) { excludes(t, dir, "first", "hidden.txt\n") },
			run:    []step{func(t *testing.T, dir string) { excludes(t, dir, "second", "hidden.txt\n") }, hide}},
		{name: "excludesFile grew", cause: `/.git/rules" changed during the run`,
			before: func(t *testing.T, dir string) { excludes(t, dir, "rules", "# none\n") },
			run:    []step{func(t *testing.T, dir string) { write(t, dir, ".git/rules", "# none\nhidden.txt\n") }, hide}},
		{name: "tracked gitignore grew", cause: `"sub/.gitignore" changed during the run`,
			before: func(t *testing.T, dir string) {
				write(t, dir, "sub/.gitignore", "# rules\n")
				commitAll(t, dir)
			},
			run: []step{func(t *testing.T, dir string) {
				write(t, dir, "sub/.gitignore", "# rules\n*.tmp\n")
				write(t, dir, "sub/hidden.tmp", "hidden\n")
			}}},
		{name: "new gitignore", cause: `".gitignore" changed during the run`, run: newRules(".gitignore", "hidden.dat\n")},
		{name: "new gitignore that ignores itself", cause: `"sub/.gitignore" changed during the run`, run: newRules("sub/.gitignore", "*\n")},
		{name: "new gitignore in capitals", cause: `"sub/.GITIGNORE" changed during the run`, run: newRules("sub/.GITIGNORE", "*\n")},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if test.ctime && runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
				t.Skip("the change time is read on darwin and linux only")
			}
			dir := newRepo(t)
			if err := os.MkdirAll(filepath.Join(dir, ".git", "info"), 0o755); err != nil {
				t.Fatal(err)
			}
			if test.before != nil {
				test.before(t, dir)
			}

			report := measure(t, dir, [][]string{{"declared.txt"}}, func() {
				for _, run := range test.run {
					run(t, dir)
				}
			})

			wantOmitted(t, report, reasonMeasurementFail, test.cause+", so git may hide changes")
		})
	}
}

// Settings and rules that are spelled out but do not move still measure, and
// so do rule files that git never reads, which are those in an ignored
// directory. A tracked file stays measured when an ignore rule matches it.
func TestStableSettingsAreStillMeasured(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	write(t, dir, ".gitignore", "file.txt\nignored.txt\nvendor/\n")
	git(t, dir, "add", ".gitignore")
	git(t, dir, "commit", "-q", "-m", "ignore rules")
	write(t, dir, "vendor/removed/.gitignore", "*\n")
	write(t, dir, ".git/rules", "*.log\n")
	git(t, dir, "config", "core.excludesFile", filepath.Join(dir, ".git", "rules"))
	git(t, dir, "config", "core.trustctime", "true")
	git(t, dir, "config", "core.fileMode", "true")

	report := measure(t, dir, [][]string{{"declared.txt"}}, func() {
		write(t, dir, "file.txt", "two\n")
		write(t, dir, "ignored.txt", "ignored\n")
		write(t, dir, "run.log", "ignored\n")
		remove(t, dir, "vendor/removed")
		write(t, dir, "vendor/added/.gitignore", "*\n")
		copyRepo(t, filepath.Join(dir, "vendor/checkout"))
	})

	wantFiles(t, report.Changes, "modified file.txt +1 -1")
	wantUndeclared(t, report, "file.txt")
}
