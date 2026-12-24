package worktree

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// listedBy is a repository at root whose git lists the given worktrees and refs.
func listedBy(root, worktrees, refs string) repository {
	answers := map[string]string{
		"rev-parse --git-dir":                                         filepath.Join(root, ".git"),
		"rev-parse --git-common-dir":                                  filepath.Join(root, ".git"),
		"rev-parse --show-toplevel":                                   root,
		"rev-parse HEAD":                                              "abc123",
		"worktree list --porcelain":                                   worktrees,
		"for-each-ref --format=%(refname) refs/heads":                 refs,
		"for-each-ref --merged=abc123 --format=%(refname) refs/heads": refs,
	}
	return repository{git: func(_ context.Context, _ string, args ...string) (string, error) {
		return answers[strings.Join(args, " ")], nil // no answer is a clean status
	}}
}

// Nothing is listed, and so nothing can be removed, when git says anything that
// the managed layout does not explain.
func TestListJudgesWhatGitSays(t *testing.T) {
	root := t.TempDir()
	dir := managedDir(root)
	path := func(name string) string { return filepath.Join(dir, name) }
	at := func(path string, lines ...string) string {
		return "worktree " + path + "\n" + strings.Join(lines, "\n") + "\n\n"
	}
	managed := func(name string, extra ...string) string {
		return at(path(name), append([]string{"HEAD abc123", "branch refs/heads/run/" + name}, extra...)...)
	}
	ref := func(name string) string { return "refs/heads/run/" + name + "\n" }
	long := strings.Repeat("a", 64)

	for name, tc := range map[string]struct {
		worktrees, refs string
		names           []string
		want            string
	}{
		"nothing": {},
		"sorted by name": {
			worktrees: managed("bravo") + managed("alpha"),
			refs:      ref("bravo") + ref("alpha"),
			names:     []string{"alpha", "bravo"},
		},
		"other worktrees and refs are ignored": {
			worktrees: at("/elsewhere", "detached", "bare", "locked reason", "prunable stale") +
				at(filepath.Dir(dir), "branch refs/heads/feature") + managed(long),
			refs:  "refs/tags/run/a\nrun/b\nrefs/heads/feature/run/c\n\nrefs/heads/main\n" + ref(long),
			names: []string{long},
		},
		"block without a path":     {worktrees: "branch refs/heads/run/alpha\n", want: "entry missing worktree path"},
		"two path lines":           {worktrees: at(path("alpha"), "worktree "+path("alpha")), want: "duplicate worktree line"},
		"two branch lines":         {worktrees: managed("alpha", "branch refs/heads/run/alpha"), want: "duplicate branch line"},
		"unknown line":             {worktrees: managed("alpha", "bogus value"), want: "unexpected line"},
		"overlong line":            {worktrees: at(strings.Repeat("x", 128*1024)), want: "token too long"},
		"too many worktrees":       {worktrees: strings.Repeat(at("/x", "branch refs/heads/x"), 4097), want: "too many entries"},
		"no branch":                {worktrees: at(path("alpha")), refs: ref("alpha"), want: "is missing its branch"},
		"detached":                 {worktrees: at(path("alpha"), "detached"), refs: ref("alpha"), want: "is missing its branch"},
		"another branch":           {worktrees: at(path("alpha"), "branch refs/heads/run/beta"), refs: ref("beta"), want: `points to "refs/heads/run/beta"`},
		"bare":                     {worktrees: managed("alpha", "bare"), want: "is bare"},
		"locked":                   {worktrees: managed("alpha", "locked"), want: "is locked"},
		"prunable":                 {worktrees: managed("alpha", "prunable"), want: "is prunable"},
		"listed twice":             {worktrees: managed("alpha") + managed("alpha"), want: "duplicate managed checkout"},
		"the managed directory":    {worktrees: at(dir), want: "is missing a name"},
		"nested path":              {worktrees: at(path("a/b")), want: "is nested"},
		"invalid name":             {worktrees: at(path("Bad_Name")), want: "has invalid name"},
		"overlong name":            {worktrees: at(path(long + "a")), want: "has invalid name"},
		"relative path":            {worktrees: at("relative/path"), want: "is not absolute"},
		"unclean path":             {worktrees: at(dir + "/./alpha"), want: "is not clean"},
		"checkout without its ref": {worktrees: managed("alpha"), want: `is missing branch "run/alpha"`},
		"ref without its checkout": {refs: ref("alpha"), want: `managed branch "run/alpha" is missing its checkout`},
		"invalid ref name":         {refs: ref("Bad"), want: "has invalid name"},
		"ref twice":                {refs: ref("alpha") + ref("alpha"), want: "duplicate managed branch"},
		"too many refs":            {refs: strings.Repeat("refs/heads/x\n", 4097), want: "too many entries"},
		"overlong ref":             {refs: ref(strings.Repeat("x", 128*1024)), want: "token too long"},
	} {
		entries, err := listedBy(root, tc.worktrees, tc.refs).list(t.Context(), root)
		if tc.want != "" {
			if entries != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: list = %+v, %v, want %q", name, entries, err, tc.want)
			}
			continue
		}
		var want []Entry
		for _, listed := range tc.names {
			want = append(want, Entry{Name: listed, Path: path(listed), Branch: BranchFor(listed), Merged: true})
		}
		if err != nil || !slices.Equal(entries, want) {
			t.Errorf("%s: list = %+v, %v, want %+v", name, entries, err, want)
		}
	}
}

func TestListFailsWhenAStepFails(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	alpha := mustPrepare(t, root, "alpha")
	for step, want := range map[string]string{
		"rev-parse --git-dir":                     "resolve repository root: ",
		"rev-parse HEAD":                          "resolve caller HEAD: ",
		"worktree list":                           "list worktrees: ",
		"for-each-ref --format":                   "list run branches: ",
		"for-each-ref --merged":                   "list merged run branches: ",
		"-c status.showUntrackedFiles=all status": fmt.Sprintf("inspect worktree %q: ", alpha.Path),
	} {
		repo := gitWith(func(_ context.Context, command string) error {
			if strings.HasPrefix(command, step) {
				return errors.New("injected")
			}
			return nil
		})
		if entries, err := repo.list(t.Context(), root); entries != nil || err == nil || err.Error() != want+"injected" {
			t.Errorf("%s fails: list = %+v, %v, want %q", step, entries, err, want+"injected")
		}
	}
}
