package snapshot

import (
	"errors"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/worktree"
)

// A run with no usable controller result still carries the fields the JSON
// document promises: changes always, and writes when the request declared them.
func TestAbandonedKeepsTheResultContract(t *testing.T) {
	for name, declared := range map[string]bool{"writes declared": true, "writes not declared": false} {
		t.Run(name, func(t *testing.T) {
			task := fixtureTask()
			if !declared {
				task.Writes = run.WriteDeclaration{}
			}
			accepted := acceptance(task)
			accepted.Worktree = &worktree.Prepared{Name: "issue-1", Path: "/wt/issue-1", Branch: "run/issue-1", Head: "cafe1234"}
			snap, err := New(accepted)
			if err != nil {
				t.Fatal(err)
			}
			launch := Launch{Process: ProcessIdentity{PID: 42, CreateTime: 100}, StartedAt: fixtureTime}
			got, err := snap.Abandoned(errors.New("controller vanished"), map[int]Launch{1: launch}, fixtureTime.Add(time.Minute))
			if err != nil {
				t.Fatal(err)
			}
			if err := got.Validate(); err != nil {
				t.Fatal(err)
			}
			result, worker := got.Result, got.Workers[0]
			if got.State != RunFailed || got.Error != "controller vanished" {
				t.Errorf("state = %q, error = %q, want failed by the cause", got.State, got.Error)
			}
			want := run.Worktree{Path: "/wt/issue-1", Branch: "run/issue-1"}
			if result.Worktree == nil || *result.Worktree != want {
				t.Errorf("result.worktree = %+v, want %+v", result.Worktree, want)
			}
			if result.Changes == nil || result.Changes.Omitted != "measurement failed" {
				t.Errorf("result.changes = %+v, want omitted", result.Changes)
			}
			if (result.Writes != nil) != declared || declared && result.Writes.Skipped != "change manifest unavailable" {
				t.Errorf("result.writes = %+v, want present and skipped = %v", result.Writes, declared)
			}
			if worker.Result.Status != pi.StatusError || worker.Result.Error != "controller vanished" || worker.Process == nil {
				t.Errorf("worker = %+v, want an error by the cause that keeps its launch", worker)
			}
		})
	}
}
