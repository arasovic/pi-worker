package snapshot

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/runlog"
	"github.com/arasovic/pi-worker/internal/worktree"
)

func TestNewQueuesEveryTask(t *testing.T) {
	a := acceptance(fixtureTask("a.txt"), fixtureTask("b.txt"))
	a.AcceptedAt = fixtureTime.Add(time.Second / 2).In(time.FixedZone("east", 3600))
	prepared := worktree.Prepared{Name: "wt", Path: "/tmp/wt", Branch: "run/wt", Head: "abc123"}
	a.Worktree = &prepared

	got, err := New(a)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	wantWorktree := prepared
	prepared.Path = "/changed" // the snapshot holds a copy

	tasks := run.ProjectTasks(a.Tasks)
	queued := func(id int) Worker {
		return Worker{WorkerID: id, State: WorkerQueued, AcceptedAt: fixtureTime,
			QueueDeadline: fixtureTime.Add(run.QueueBudget), ExecutionTimeout: "1m0s", Task: tasks[id-1]}
	}
	want := Snapshot{
		SchemaVersion: 1, RunID: a.RunID, State: RunAccepted,
		AcceptedAt: fixtureTime, UpdatedAt: fixtureTime,
		Workspace: "/ws", Worktree: &wantWorktree, Supervisor: a.Supervisor,
		Workers: []Worker{queued(1), queued(2)},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("New = %+v\nwant %+v", got, want)
	}
	stored, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if strings.Contains(string(stored), "hello world") {
		t.Fatalf("the snapshot holds data file content: %s", stored)
	}
}

func TestNewRefusesAnImpossibleAcceptance(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Acceptance)
		want string
	}{
		{"malformed run id", func(a *Acceptance) { a.RunID = "not-a-run-id" }, "runId"},
		{"run id of another time", func(a *Acceptance) { a.RunID = runlog.RunID(fixtureTime.Add(time.Hour)) }, "runId: prefix"},
		{"no acceptance time", func(a *Acceptance) { a.AcceptedAt = time.Time{} }, "acceptedAt must not be zero"},
		{"no workspace", func(a *Acceptance) { a.Workspace = "" }, "workspace is required"},
		{"no supervisor pid", func(a *Acceptance) { a.Supervisor.PID = 0 }, "supervisor: pid must be positive"},
		{"no supervisor create time", func(a *Acceptance) { a.Supervisor.CreateTime = 0 }, "supervisor: createTime must be positive"},
		{"no tasks", func(a *Acceptance) { a.Tasks = nil }, "at least one task required"},
		{"too many tasks", func(a *Acceptance) { a.Tasks = make([]run.Task, run.MaxTasks+1) }, "tasks supported"},
		{"no execution timeout", func(a *Acceptance) { a.ExecutionTimeout = 0 }, "executionTimeout must be positive"},
		{"invalid as a snapshot", func(a *Acceptance) { a.Tasks[0].Model = "no-slash" }, "model must be provider/id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := acceptance()
			tc.edit(&a)
			if _, err := New(a); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("New = %v, want %q", err, tc.want)
			}
		})
	}
}
