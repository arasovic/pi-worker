package run

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/gitchange"
	"github.com/arasovic/pi-worker/internal/pi"
)

// gitchange owns the measuring rules. These tests cover when the controller
// asks and what it does with the answer.

func changedPaths(changes *gitchange.Changes) []string {
	var paths []string
	for _, file := range changes.Files {
		paths = append(paths, file.Path)
	}
	return paths
}

// The second task puts the first task's file back. Only the stamp taken when
// the first task finished can tell.
func TestEachTaskIsStampedBeforeTheNextOneRuns(t *testing.T) {
	dir := newRepo(t)
	worker := workerFunc(func(_ context.Context, req pi.WorkerRequest) pi.WorkerResult {
		if req.WorkerID == 1 {
			write(t, dir, "a.txt", "changed by the first\n")
		} else {
			write(t, dir, "a.txt", "a\n")
			write(t, dir, "b.txt", "changed by the second\n")
		}
		return completed(req)
	})
	req := validRequest("first", "second")
	req.Workspace = dir
	req.Tasks[0].Writes, req.Tasks[1].Writes = declaredPaths("a.txt"), declaredPaths("b.txt")

	result, err := New(worker, preparedAdmission(t, openGate(t, 1), time.Now(), 2)).Run(context.Background(), req)

	if err != nil {
		t.Fatal(err)
	}
	if got := changedPaths(result.Changes); !reflect.DeepEqual(got, []string{"b.txt"}) {
		t.Errorf("changes = %v, want b.txt", got)
	}
	if want := (&gitchange.WriteCheck{Undeclared: []string{"a.txt"}, UndeclaredCount: 1}); !reflect.DeepEqual(result.Writes, want) {
		t.Errorf("writes = %+v, want %+v", result.Writes, want)
	}
}

func TestFailedWorkerStillReportsWhatItDid(t *testing.T) {
	dir := newRepo(t)
	worker := workerFunc(func(_ context.Context, req pi.WorkerRequest) pi.WorkerResult {
		write(t, dir, "new.txt", "new\n")
		git(t, dir, "add", "new.txt")
		git(t, dir, "commit", "-q", "-m", "work")
		return pi.WorkerResult{Status: pi.StatusFailed, Error: "no final text"}
	})
	req := validRequest("a")
	req.Workspace = dir

	result, err := runAdmitted(t, context.Background(), worker, req)

	if err != nil || result.Status != contracts.RunFailed {
		t.Fatalf("status = %q, %v, want failed", result.Status, err)
	}
	if got := changedPaths(result.Changes); !reflect.DeepEqual(got, []string{"new.txt"}) || result.Git == nil {
		t.Errorf("changes = %v, git = %+v, want new.txt and the commit", got, result.Git)
	}
}

// The cancel comes as the last worker ends or while git measures its work.
func TestCancelledRunIsStillMeasured(t *testing.T) {
	for _, measuring := range []bool{false, true} {
		t.Run(fmt.Sprintf("measuring=%v", measuring), func(t *testing.T) {
			dir := newRepo(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			worker := workerFunc(func(_ context.Context, req pi.WorkerRequest) pi.WorkerResult {
				write(t, dir, "stray.txt", "half done\n")
				if !measuring {
					cancel()
				}
				return completed(req)
			})
			req := validRequest("a")
			req.Workspace = dir
			req.Tasks[0].Writes = declaredPaths("declared.txt")
			req.Verify = []string{"check"}
			controller := New(worker, admitted(t, 1))
			controller.runCheck = func(context.Context, string, []string) (Verification, error) {
				t.Error("the check ran")
				return Verification{}, nil
			}
			if measuring {
				// The first inspection is the one before the run.
				duringNthGit(t, "--is-inside-work-tree", 2, cancel)
			}

			result, err := controller.Run(ctx, req)

			if err != nil || result.Status != contracts.RunCancelled {
				t.Errorf("status = %q, %v, want cancelled", result.Status, err)
			}
			if got := changedPaths(result.Changes); !reflect.DeepEqual(got, []string{"stray.txt"}) {
				t.Errorf("changes = %v, want stray.txt", got)
			}
			if result.Writes == nil || !reflect.DeepEqual(result.Writes.Undeclared, []string{"stray.txt"}) {
				t.Errorf("writes = %+v, want stray.txt undeclared", result.Writes)
			}
		})
	}
}

// failNthGit makes the nth git command containing match fail.
func failNthGit(t *testing.T, match string, nth int) {
	t.Helper()
	fakeGit(t, match, nth, "")
}

// duringNthGit calls act while the nth git command containing match waits.
func duringNthGit(t *testing.T, match string, nth int, act func()) {
	t.Helper()
	pipe := filepath.Join(t.TempDir(), "hold")
	if err := exec.Command("mkfifo", pipe).Run(); err != nil {
		t.Fatal(err)
	}
	fakeGit(t, match, nth, pipe)
	go func() {
		// Opening the pipe takes until that command reads it.
		held, err := os.OpenFile(pipe, os.O_WRONLY, 0)
		if err != nil {
			t.Error(err)
			return
		}
		act()
		held.Close()
	}()
}

// fakeGit puts the fake git on PATH. The nth command containing match fails, or
// with a pipe waits until that is closed.
func fakeGit(t *testing.T, match string, nth int, pipe string) {
	t.Helper()
	script, err := filepath.Abs("../gitchange/testdata/fake-git")
	if err != nil {
		t.Fatal(err)
	}
	// git's own binary: the macOS /usr/bin/git shim is slow from a script.
	execPath, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(script, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_GIT_REAL", filepath.Join(strings.TrimSpace(string(execPath)), "git"))
	t.Setenv("FAKE_GIT_MATCH", match)
	t.Setenv("FAKE_GIT_NTH", strconv.Itoa(nth))
	t.Setenv("FAKE_GIT_COUNT", filepath.Join(bin, "count"))
	t.Setenv("FAKE_GIT_HOLD", pipe)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// Two tasks that declare their paths are stamped after each task and once at
// the end, so an unchecked failure would read as no interference.
func TestFailedStampIsARunError(t *testing.T) {
	for _, test := range []struct {
		name string
		nth  int
		want string
	}{
		{"after a task", 1, "controller: settlement snapshot task "},
		{"at the end", 3, "controller: final snapshot: "},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := validRequest("a", "b")
			req.Workspace = newRepo(t)
			req.Tasks[0].Writes, req.Tasks[1].Writes = declaredPaths("a.txt"), declaredPaths("b.txt")
			// One task at a time, so that the nth command is always the same one.
			accepted := preparedAdmission(t, openGate(t, 1), time.Now(), 2)
			failNthGit(t, "diff --name-only", test.nth)

			result, err := New(succeed, accepted).Run(context.Background(), req)

			if err == nil || !strings.HasPrefix(err.Error(), test.want) || !reflect.DeepEqual(result, Result{}) {
				t.Errorf("result = %+v, error = %v, want only %q", result, err, test.want)
			}
		})
	}
}
