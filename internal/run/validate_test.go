package run

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/arasovic/pi-worker/internal/pi"
)

func writingTasks(writes ...WriteDeclaration) []Task {
	tasks := make([]Task, len(writes))
	for i, declaration := range writes {
		tasks[i] = Task{Prompt: "p", Model: "acme/m-1", Writes: declaration}
	}
	return tasks
}

func TestValidateRejects(t *testing.T) {
	withTasks := func(tasks []Task) Request { return Request{Tasks: tasks, Workspace: "/workspace"} }
	writes := func(paths ...string) Request { return withTasks(writingTasks(declaredPaths(paths...))) }
	two := func(a, b []string) Request {
		return withTasks(writingTasks(declaredPaths(a...), declaredPaths(b...)))
	}
	paths := func(p ...string) []string { return p }
	overlap := func(a, b string) string {
		return fmt.Sprintf("task 1 and task 2 declare overlapping write paths %q and %q", a, b)
	}

	for _, test := range []struct {
		name string
		req  Request
		want string
	}{
		{"no workspace", Request{Tasks: validRequest("a").Tasks}, "workspace is required"},
		{"no task", validRequest(), "at least one task is required"},
		{"four tasks", validRequest("a", "b", "c", "d"), "at most 3 tasks are supported, got 4"},
		{"no model", withTasks([]Task{{Prompt: "a", Model: "m"}, {Prompt: "b"}}), "task 2: model is required"},
		{"blank prompt", validRequest("a", " "), "task 2 is empty"},
		{"empty path", writes(""), `task 1: write path "" is empty or whitespace-only`},
		{"blank path", writes("   "), `task 1: write path "   " is empty or whitespace-only`},
		{"absolute path", writes("/etc/passwd"), `task 1: write path "/etc/passwd" is absolute; declare paths relative to the workspace`},
		{"parent", writes("../outside"), `task 1: write path "../outside" escapes the workspace`},
		{"parent after cleaning", writes("src/../../outside"), `task 1: write path "src/../../outside" escapes the workspace`},
		{"only parent after cleaning", writes("a/../.."), `task 1: write path "a/../.." escapes the workspace`},
		{"whole workspace", writes("."), `task 1: write path "." declares the whole workspace`},
		{"whole workspace after cleaning", writes("a/.."), `task 1: write path "a/.." declares the whole workspace`},
		{"repeated path", writes("src/a", "./src/a"), `task 1 declares write path "src/a" more than once`},
		{"partial declaration", withTasks(writingTasks(declaredPaths("a"), WriteDeclaration{})),
			"task 2 declared no writes while another task declared: the declaration is all-or-none; declare this task's paths, or declare the empty set if it writes nothing"},
		{"same path", two(paths("src/a"), paths("src/a")), overlap("src/a", "src/a")},
		{"second inside first", two(paths("src/a"), paths("src/a/b.go")), overlap("src/a", "src/a/b.go")},
		{"first inside second", two(paths("src/a/b.go"), paths("src/a")), overlap("src/a/b.go", "src/a")},
		{"same after cleaning", two(paths("src//a/"), paths("src/a")), overlap("src/a", "src/a")},
		{"one of several paths", two(paths("src/b", "src/a"), paths("src/a/c.go")), overlap("src/a", "src/a/c.go")},
	} {
		if err := validate(test.req); err == nil || err.Error() != test.want {
			t.Errorf("%s: error = %v, want %q", test.name, err, test.want)
		}
	}
}

func TestValidateAcceptsDisjointWrites(t *testing.T) {
	for name, tasks := range map[string][]Task{
		"no declaration":        writingTasks(WriteDeclaration{}, WriteDeclaration{}),
		"disjoint files":        writingTasks(declaredPaths("src/a", "src/b"), declaredPaths("src/c")),
		"shared name prefix":    writingTasks(declaredPaths("src/a"), declaredPaths("src/ab")),
		"one writes nothing":    writingTasks(declaredPaths(), declaredPaths("src/a")),
		"leading dot in a name": writingTasks(declaredPaths(".hidden"), declaredPaths("..also")),
	} {
		if err := ValidateWrites(tasks); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestValidateLimitsDeclaredPaths(t *testing.T) {
	many := make([]string, MaxDeclaredWritePaths+1)
	for i := range many {
		many[i] = fmt.Sprintf("dir/path-%05d.txt", i)
	}
	if err := ValidateWrites(writingTasks(declaredPaths(many[1:]...))); err != nil {
		t.Errorf("at the limit: %v", err)
	}
	want := "the run declares 10001 write paths; at most 10000 are allowed"
	if err := ValidateWrites(writingTasks(declaredPaths(many...))); err == nil || err.Error() != want {
		t.Errorf("over the limit: error = %v, want %q", err, want)
	}
}

func TestRejectedRequestStartsNoWorker(t *testing.T) {
	worker := workerFunc(func(context.Context, pi.WorkerRequest) pi.WorkerResult {
		t.Error("a worker started")
		return pi.WorkerResult{}
	})
	req := validRequest("a", "b")
	req.Tasks[0].Writes = declaredPaths("a.txt")

	result, err := runAdmitted(t, context.Background(), worker, req)

	if err == nil || !reflect.DeepEqual(result, Result{}) {
		t.Errorf("result = %+v, %v, want only an error", result, err)
	}
}
