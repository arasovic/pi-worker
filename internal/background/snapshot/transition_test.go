package snapshot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/worktree"
)

// The controller's error decides the status and outcome over the completed
// workers. A --verify command that is cut off ends a run this way.
func TestFinishedTakesTheOutcomeFromTheError(t *testing.T) {
	for _, tc := range []struct {
		cause   error
		status  contracts.RunStatus
		outcome contracts.Outcome
	}{
		{context.DeadlineExceeded, contracts.RunTimedOut, contracts.OutcomeTimeout},
		{context.Canceled, contracts.RunCancelled, contracts.OutcomeCancelled},
		{errors.New("no such command"), contracts.RunFailed, contracts.OutcomeInternalError},
	} {
		end := Ending{
			Result: run.Result{Status: contracts.RunCompleted, Workers: []pi.WorkerResult{{Model: "fake/model", Status: pi.StatusCompleted}}},
			Err:    fmt.Errorf("verification: %w", tc.cause),
			At:     fixtureTime.Add(time.Second),
		}
		got, err := newSnapshot(t).Finished(end)
		if err != nil {
			t.Fatal(err)
		}
		if err := got.Validate(); err != nil {
			t.Fatal(err)
		}
		if *got.Status != tc.status || *got.Outcome != tc.outcome || got.Error != end.Err.Error() {
			t.Errorf("%v: status = %q, outcome = %q, error = %q, want %q and %q",
				tc.cause, *got.Status, *got.Outcome, got.Error, tc.status, tc.outcome)
		}
		if got.Workers[0].State != WorkerCompleted {
			t.Errorf("%v: worker state = %q, want completed", tc.cause, got.Workers[0].State)
		}
	}
}

// A result too large to store loses its answer texts and says so. A completed
// run then counts as failed, and an earlier failure keeps its outcome.
func TestWithoutAnswers(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  contracts.RunStatus
		second  pi.Status
		state   RunState
		outcome contracts.Outcome
	}{
		{"completed", contracts.RunCompleted, pi.StatusCompleted, RunFailed, contracts.OutcomeInternalError},
		{"partial", contracts.RunPartial, pi.StatusFailed, RunPartial, contracts.OutcomePartial},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := run.Result{Status: tc.status, Workers: []pi.WorkerResult{
				{Model: "fake/model", Status: pi.StatusCompleted, Explanation: "long answer"},
				{Model: "fake/model", Status: tc.second, PartialExplanation: "long part"},
			}}
			done, err := newSnapshot(t, fixtureTask("a"), fixtureTask("b")).
				Finished(Ending{Result: result, At: fixtureTime.Add(time.Second)})
			if err != nil {
				t.Fatal(err)
			}
			got := done.WithoutAnswers(&TooLargeError{"41943040 bytes"})
			if err := got.Validate(); err != nil {
				t.Fatal(err)
			}
			if got.State != tc.state || *got.Outcome != tc.outcome || got.Result.Outcome != tc.outcome ||
				!strings.HasPrefix(got.Error, "result too large to store (41943040 bytes);") {
				t.Errorf("state = %q, outcome = %q, error = %q", got.State, *got.Outcome, got.Error)
			}
			for i, w := range got.Workers {
				for _, r := range []pi.WorkerResult{*w.Result, got.Result.Workers[i]} {
					if r.Explanation != "" || r.PartialExplanation != "" {
						t.Errorf("worker %d kept %q %q", i+1, r.Explanation, r.PartialExplanation)
					}
				}
			}
			// The caller's result keeps its texts.
			if done.Workers[0].Result.Explanation != "long answer" || done.Result.Workers[0].Explanation != "long answer" {
				t.Errorf("the input snapshot changed: %+v", done.Result.Workers[0])
			}
		})
	}
}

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
			if result.Changes == nil || result.Changes.Omitted != "measurement failed" || result.Changes.Cause != "controller vanished" {
				t.Errorf("result.changes = %+v, want omitted by the cause", result.Changes)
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
