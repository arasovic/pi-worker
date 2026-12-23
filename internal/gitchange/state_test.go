package gitchange

import (
	"context"
	"reflect"
	"testing"
)

func TestInspect(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		work func(t *testing.T, dir string)
		want func(t *testing.T, dir string) *State
	}{
		{name: "clean", want: func(t *testing.T, dir string) *State {
			return &State{Head: git(t, dir, "rev-parse", "HEAD"), Branch: git(t, dir, "rev-parse", "--abbrev-ref", "HEAD")}
		}},
		{name: "modified", work: func(t *testing.T, dir string) { write(t, dir, "file.txt", "two\n") },
			want: func(t *testing.T, dir string) *State {
				return &State{Head: git(t, dir, "rev-parse", "HEAD"), Branch: git(t, dir, "rev-parse", "--abbrev-ref", "HEAD"), Dirty: true}
			}},
		{name: "detached", work: func(t *testing.T, dir string) { git(t, dir, "checkout", "-q", "--detach") },
			want: func(t *testing.T, dir string) *State { return &State{Head: git(t, dir, "rev-parse", "HEAD")} }},
		{name: "unborn", work: func(t *testing.T, dir string) {
			remove(t, dir, ".git")
			remove(t, dir, "file.txt")
			git(t, dir, "init", "-q")
		}, want: func(*testing.T, string) *State { return &State{} }},
		{name: "outside a work tree", work: func(t *testing.T, dir string) { remove(t, dir, ".git") },
			want: func(*testing.T, string) *State { return nil }},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			dir := newRepo(t)
			if test.work != nil {
				test.work(t, dir)
			}

			got, err := Inspect(context.Background(), dir)

			want := test.want(t, dir)
			if want != nil {
				want.StashEntries = []string{}
			}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("Inspect = %+v, %v, want %+v", got, err, want)
			}
		})
	}
}

// All three entries carry the same subject, so only the commit tells them apart.
func TestStashEntriesAreComparedByIdentity(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	push := func(content string) string {
		write(t, dir, "file.txt", content)
		git(t, dir, "stash", "push", "-q")
		return git(t, dir, "stash", "list", "-1", "--format=%H %gs")
	}
	push("kept\n")
	dropped := push("dropped\n")
	var added string

	report := measure(t, dir, nil, func() {
		git(t, dir, "stash", "drop", "-q")
		added = push("added\n")
	})

	if report.Git == nil || report.Git.Before.Stashes != 2 || report.Git.After.Stashes != 2 {
		t.Fatalf("git = %+v, want a change with two stashes before and after", report.Git)
	}
	want := &StashChange{Added: []string{added}, Removed: []string{dropped}}
	if !reflect.DeepEqual(report.Git.Stash, want) {
		t.Errorf("stash = %+v, want %+v", report.Git.Stash, want)
	}
}

func TestDiffStateReportsOnlyMoves(t *testing.T) {
	t.Parallel()
	before := State{Head: "a", Branch: "main", StashEntries: []string{"s WIP"}}
	for _, test := range []struct {
		name  string
		after State
		moved bool
	}{
		{name: "same", after: before},
		{name: "dirty only", after: State{Head: "a", Branch: "main", Dirty: true, StashEntries: []string{"s WIP"}}},
		{name: "head", after: State{Head: "b", Branch: "main", StashEntries: []string{"s WIP"}}, moved: true},
		{name: "branch", after: State{Head: "a", Branch: "other", StashEntries: []string{"s WIP"}}, moved: true},
		{name: "stash", after: State{Head: "a", Branch: "main"}, moved: true},
	} {
		if change := diffState(&before, &test.after); (change != nil) != test.moved {
			t.Errorf("%s: change = %+v, want moved %v", test.name, change, test.moved)
		}
	}
}

func TestReportMeasuresAfterTheRunContextEnded(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	baseline := Capture(ctx, dir, [][]string{{"new.txt"}})

	write(t, dir, "file.txt", "stashed\n")
	git(t, dir, "stash", "push", "-q")
	write(t, dir, "new.txt", "left behind\n")
	cancel()
	compared, err := baseline.Compare()
	if err != nil {
		t.Fatal(err)
	}
	report := compared.Report()

	if report.Git == nil || report.Git.After.Stashes != 1 {
		t.Errorf("git = %+v, want the new stash entry", report.Git)
	}
	wantFiles(t, report.Changes, "added new.txt +1 -0")
	wantUndeclared(t, report)
}
