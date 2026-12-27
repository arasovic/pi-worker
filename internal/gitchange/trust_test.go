package gitchange

import (
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// An empty diff proves nothing when a file was marked during the run, or when
// what git ignores moved.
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
	const skipWorktreeSet = `"file.txt" is marked skip-worktree`
	// leftOut is what a sparse checkout does with a file.
	leftOut := func(t *testing.T, dir string) { skipWorktree(t, dir); remove(t, dir, "file.txt") }

	for _, test := range []struct {
		name   string
		cause  string
		before step
		run    []step
		ctime  bool // needs the change time, which is read on darwin and linux
	}{
		{name: "skip-worktree set", cause: skipWorktreeSet, run: []step{skipWorktree, rewriteTracked}},
		{name: "assume-unchanged set", cause: `"file.txt" is marked assume-unchanged`,
			run: []step{gitStep("update-index", "--assume-unchanged", "--", "file.txt"), rewriteTracked}},
		{name: "deleted and marked", cause: skipWorktreeSet, run: []step{leftOut}},
		{name: "left out until the run", cause: skipWorktreeSet, before: leftOut, run: []step{rewriteTracked}},
		{name: "left out, and another version staged", cause: skipWorktreeSet, before: leftOut,
			run: []step{gitStep("update-index", "--chmod=+x", "--", "file.txt")}},
		{name: "info/exclude rewritten", cause: "info/exclude changed during the run", run: []step{
			func(t *testing.T, dir string) { write(t, dir, exclude, "hidden.txt\n") }, hide}},
		{name: "info/exclude rewritten at the same size and time", cause: "info/exclude changed during the run", ctime: true,
			before: func(t *testing.T, dir string) { write(t, dir, exclude, "aaaaaa.tmp\n") },
			run:    []step{func(t *testing.T, dir string) { rewrite(t, dir, exclude, "hidden.txt\n") }, hide}},
		{name: "excludesFile pointed elsewhere", cause: "core.excludesFile changed during the run",
			before: func(t *testing.T, dir string) { excludes(t, dir, "first", "hidden.txt\n") },
			run:    []step{func(t *testing.T, dir string) { excludes(t, dir, "second", "hidden.txt\n") }, hide}},
		{name: "excludesFile grew", cause: `/.git/rules " changed during the run`,
			before: func(t *testing.T, dir string) {
				excludes(t, dir, "rules ", "# none\n")
				git(t, dir, "config", "core.excludesFile", fromUserHome(t, filepath.Join(dir, ".git", "rules ")))
			},
			run: []step{func(t *testing.T, dir string) { write(t, dir, ".git/rules ", "# none\nhidden.txt\n") }, hide}},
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

// fromUserHome spells path as ~user/../.., which only git resolves.
func fromUserHome(t *testing.T, path string) string {
	t.Helper()
	current, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	account, err := user.Lookup(current.Username) // Current can answer with $HOME
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(account.HomeDir, path)
	if err != nil {
		t.Fatal(err)
	}
	return "~" + account.Username + "/" + relative
}

// Without core.excludesFile git reads a file below one of these directories.
func TestDefaultExcludesFileIsWatched(t *testing.T) {
	for variable, file := range map[string]string{"XDG_CONFIG_HOME": "git/ignore", "HOME": ".config/git/ignore"} {
		t.Run(variable, func(t *testing.T) {
			dir, config := newRepo(t), t.TempDir()
			t.Setenv(variable, config)

			report := measure(t, dir, nil, func() {
				write(t, config, file, "hidden.txt\n")
				write(t, dir, "hidden.txt", "hidden\n")
			})

			wantOmitted(t, report, reasonMeasurementFail, "/"+file+`" changed during the run, so git may hide changes`)
		})
	}
}

// git does not compare a marked file, so its stamp has to tell. The second task
// claimed one and never started.
func TestMarkedFilesAreMeasured(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	marked := []string{"changed.txt", "deleted.txt", "kept.txt", "unmarked.txt"}
	for _, path := range append(marked, "assumed.txt", "away/left-out.txt") {
		write(t, dir, path, "one\n")
	}
	commitAll(t, dir)
	write(t, dir, "not-committed.txt", "one\n")
	git(t, dir, "add", "not-committed.txt")
	git(t, dir, "update-index", "--assume-unchanged", "assumed.txt")
	git(t, dir, append([]string{"update-index", "--skip-worktree", "away/left-out.txt", "not-committed.txt"}, marked...)...)
	remove(t, dir, "away")
	for _, path := range append(marked, "assumed.txt") {
		write(t, dir, path, "by the user\n")
	}

	report := measure(t, dir, [][]string{{"changed.txt"}, {"kept.txt"}}, func() {
		write(t, dir, "assumed.txt", "by the run\n")
		write(t, dir, "changed.txt", "by the run\n")
		remove(t, dir, "deleted.txt")
		git(t, dir, "update-index", "--no-skip-worktree", "unmarked.txt")
	})

	wantFiles(t, report.Changes, "modified assumed.txt +0 -0 dirtyBefore", "modified changed.txt +0 -0 dirtyBefore",
		"deleted deleted.txt +0 -0 dirtyBefore")
	wantUndeclared(t, report, "assumed.txt", "deleted.txt")
}

// Each of these settings tells git to overlook one of the three changes. The
// monitor overlooks them all, because it names no file.
func TestSettingsCannotHideAChange(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	write(t, dir, "script.sh", "one\n")
	symlink(t, dir, "link", "file.txt")
	hourAgo := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "file.txt"), hourAgo, hourAgo); err != nil {
		t.Fatal(err)
	}
	commitAll(t, dir)
	write(t, dir, ".git/monitor", "#!/bin/sh\nprintf 'token\\0'\n")
	chmod(t, dir, ".git/monitor", 0o755)
	for name, value := range map[string]string{
		"core.fileMode":   "false",
		"core.trustctime": "false",
		"core.checkStat":  "minimal",
		"core.symlinks":   "false",
		"core.fsmonitor":  ".git/monitor",
	} {
		git(t, dir, "config", name, value)
	}
	git(t, dir, "status") // asks the monitor and stores its answer in the index

	report := measure(t, dir, nil, func() {
		chmod(t, dir, "script.sh", 0o755)
		// git compares the change time in whole seconds.
		time.Sleep(time.Second)
		rewrite(t, dir, "file.txt", "two\n")
		remove(t, dir, "link")
		write(t, dir, "link", "file.txt")
	})

	wantFiles(t, report.Changes, "modified file.txt +1 -1", "modified link +0 -0 noFinalNewline", "modified script.sh +0 -0")
}

// Rules that do not move still measure, and so do rule files that git never
// reads, which are those in an ignored directory. A tracked file stays measured
// when an ignore rule matches it. A file that a sparse checkout leaves out is not
// there, so git hides nothing.
func TestStableRulesAreStillMeasured(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	write(t, dir, ".gitignore", "file.txt\nignored.txt\nvendor/\n")
	write(t, dir, "out.txt", "one\n")
	write(t, dir, "out/a.txt", "one\n")
	write(t, dir, "out/b.txt", "one\n")
	git(t, dir, "add", ".gitignore", "out.txt", "out")
	git(t, dir, "commit", "-q", "-m", "ignore rules")
	git(t, dir, "update-index", "--skip-worktree", "out.txt", "out/a.txt", "out/b.txt")
	remove(t, dir, "out.txt")
	remove(t, dir, "out")
	write(t, dir, "vendor/removed/.gitignore", "*\n")
	write(t, dir, ".git/rules", "*.log\n")
	git(t, dir, "config", "core.excludesFile", filepath.Join(dir, ".git", "rules"))

	report := measure(t, dir, [][]string{{"declared.txt"}}, func() {
		write(t, dir, "file.txt", "two\n")
		write(t, dir, "ignored.txt", "ignored\n")
		write(t, dir, "run.log", "ignored\n")
		remove(t, dir, "vendor/removed")
		write(t, dir, "vendor/added/.gitignore", "*\n")
		copyRepo(t, filepath.Join(dir, "vendor/checkout"))
		// git takes the mark away from a file that is there again.
		git(t, dir, "update-index", "--no-skip-worktree", "out/b.txt")
		write(t, dir, "out/b.txt", "one\ntwo\n")
	})

	wantFiles(t, report.Changes, "modified file.txt +1 -1", "modified out/b.txt +1 -0")
	wantUndeclared(t, report, "file.txt", "out/b.txt")
}
