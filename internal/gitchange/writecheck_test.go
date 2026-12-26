package gitchange

import (
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func TestCheckWritesDeclaredForms(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		declared, changed string
		covered           bool
	}{
		{"file.txt", "file.txt", true},
		{"src/a", "src/a/b.go", true},
		{"src", "src/nested", true},
		{"internal/run/", "internal/run/x.go", true},
		{"./internal/run", "internal/run/x.go", true},
		{"internal//run", "internal/run/x.go", true},
		{"internal/./run", "internal/run/x.go", true},
		{"src/../internal/run", "internal/run/x.go", true},
		{"src/a", "src/ab.go", false},
		{"nested/a.go", "nested", false},
	} {
		check := checkWrites(&Changes{allPaths: []string{test.changed}}, []string{test.declared}, nil)
		if covered := check.UndeclaredCount == 0; covered != test.covered {
			t.Errorf("declared %q, changed %q: covered = %v, want %v", test.declared, test.changed, covered, test.covered)
		}
	}
}

func TestCheckWritesResult(t *testing.T) {
	t.Parallel()
	many := make([]string, maxChangeFiles+1)
	for i := range many {
		many[i] = fmt.Sprintf("f%03d.txt", i)
	}
	measured := func(paths ...string) *Changes { return &Changes{allPaths: paths} }
	for _, test := range []struct {
		name    string
		changes *Changes
		strays  []string
		want    *WriteCheck
	}{
		{name: "clean", changes: measured("a"), want: &WriteCheck{}},
		{name: "at the cap", changes: measured(many[:maxChangeFiles]...),
			want: &WriteCheck{Undeclared: many[:maxChangeFiles], UndeclaredCount: maxChangeFiles}},
		{name: "past the cap", changes: measured(many...),
			want: &WriteCheck{Undeclared: many[:maxChangeFiles], UndeclaredCount: maxChangeFiles + 1, Truncated: true}},
		{name: "strays join the manifest once, sorted", changes: measured("z", "a", "b"), strays: []string{"c", "b"},
			want: &WriteCheck{Undeclared: []string{"b", "c", "z"}, UndeclaredCount: 3}},
		{name: "no manifest", changes: &Changes{Omitted: "why"}, want: SkippedManifestUnavailable()},
		{name: "strays without a manifest", changes: &Changes{Omitted: "why"}, strays: []string{"z", "y", "y"},
			want: &WriteCheck{Undeclared: []string{"y", "z"}, UndeclaredCount: 2}},
	} {
		got := checkWrites(test.changes, []string{"a"}, test.strays)
		if !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s: check = %+v, want %+v", test.name, got, test.want)
		}
	}
}

func TestSettledTasks(t *testing.T) {
	t.Parallel()
	type work = func(t *testing.T, dir string)
	writes := func(pathsAndContent ...string) work {
		return func(t *testing.T, dir string) {
			for pair := range slices.Chunk(pathsAndContent, 2) {
				write(t, dir, pair[0], pair[1])
			}
		}
	}
	commit := func(path string) work {
		return func(t *testing.T, dir string) {
			git(t, dir, "add", path)
			git(t, dir, "commit", "-q", "-m", "save")
		}
	}
	idle := func(*testing.T, string) {}

	for _, test := range []struct {
		name      string
		workspace string   // below the repository root
		before    []string // files of the user, as pairs of path and content
		claims    [][]string
		tasks     []work
		want      []string
	}{
		{name: "declarations are pooled and a stray is named once",
			claims: [][]string{{"src/a"}, {"src/b"}},
			tasks:  []work{writes("src/a/a.txt", "a\n"), writes("src/b/b.txt", "b\n", "src/stray.txt", "s\n")},
			want:   []string{"src/stray.txt"}},
		{name: "committing another task's file is not a write",
			claims: [][]string{{"file.txt"}, {}},
			tasks:  []work{writes("file.txt", "edited\n"), commit("file.txt")}},
		{name: "committing a new file is not a write",
			claims: [][]string{{"new.txt"}, {}},
			tasks:  []work{writes("new.txt", "edited\n"), commit("new.txt")}},
		{name: "rewriting a settled file and committing it",
			claims: [][]string{{"file.txt"}, {}},
			tasks: []work{writes("file.txt", "edited\n"), func(t *testing.T, dir string) {
				writes("file.txt", "tampered\n")(t, dir)
				commit("file.txt")(t, dir)
			}},
			want: []string{"file.txt"}},
		{name: "putting a settled file back to the commit",
			claims: [][]string{{"file.txt"}, {}},
			tasks:  []work{writes("file.txt", "edited\n"), writes("file.txt", "one\n")},
			want:   []string{"file.txt"}},
		{name: "removing the directory the run started in", workspace: "sub",
			claims: [][]string{{"file.txt"}, {}},
			tasks:  []work{writes("sub/file.txt", "edited\n"), func(t *testing.T, dir string) { remove(t, dir, "sub") }},
			want:   []string{"sub/.keep", "sub/file.txt"}},
		// The second task declared the file and was never started.
		{name: "a claim of a task that never ran",
			claims: [][]string{{}, {"file.txt"}},
			tasks:  []work{writes("file.txt", "edited\n")},
			want:   []string{"file.txt"}},
		{name: "uncommitted files that a task claimed and never got to",
			before: []string{"file.txt", "by the user\n", "new.txt", "by the user\n", "notes.txt", "by the user\n"},
			claims: [][]string{{}, {"file.txt", "new.txt"}},
			tasks:  []work{writes("new.txt", "tampered\n")},
			want:   []string{"new.txt"}},
		// The nested repository fails the stamp of the first task only.
		{name: "rewriting a settled file after another stamp failed",
			claims: [][]string{{}, {"file.txt"}, {}},
			tasks: []work{
				func(t *testing.T, dir string) { copyRepo(t, filepath.Join(dir, "nested")) },
				func(t *testing.T, dir string) {
					remove(t, dir, "nested")
					write(t, dir, "file.txt", "edited\n")
				},
				writes("file.txt", "tampered\n"),
			},
			want: []string{"file.txt"}},
		// Mac applications write the accents of a name apart, and git composes them.
		// The names are more than one git command takes.
		{name: "a declared name with an accent apart", workspace: "sub",
			claims: [][]string{append(slices.Repeat([]string{"plain.txt"}, 201), "o\u0308zet.txt"), {}},
			tasks:  []work{writes("sub/plain.txt", "x\n", "sub/o\u0308zet.txt", "x\n"), idle}},
		{name: "nothing written", claims: [][]string{{"file.txt"}, {}}, tasks: []work{idle, idle}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			dir := newRepo(t)
			write(t, dir, "sub/.keep", "")
			commitAll(t, dir)
			writes(test.before...)(t, dir)
			var tasks []func()
			for _, task := range test.tasks {
				tasks = append(tasks, func() { task(t, dir) })
			}

			report := measure(t, filepath.Join(dir, test.workspace), test.claims, tasks...)

			wantUndeclared(t, report, test.want...)
		})
	}
}

func TestNoDeclarationNoWriteCheck(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	report := measure(t, dir, nil, func() { write(t, dir, "file.txt", "two\n") })
	if report.Writes != nil {
		t.Errorf("writes = %+v, want none", *report.Writes)
	}
}
