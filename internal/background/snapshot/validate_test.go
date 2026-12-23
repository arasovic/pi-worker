package snapshot

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/runlog"
)

func TestValidate(t *testing.T) {
	accepted := func(t *testing.T) Snapshot { return newSnapshot(t) }
	started := func(t *testing.T) Snapshot {
		s := running(newSnapshot(t))
		s.Workers[0].Activity = &pi.Activity{LastEventAt: s.UpdatedAt, LastTool: "bash", ToolCalls: 2}
		return s
	}
	finished := func(t *testing.T) Snapshot { return completed(t, newSnapshot(t)) }
	// twoWorkers gives each of two queued workers its declared paths.
	twoWorkers := func(first, second []string) func(*testing.T) Snapshot {
		return func(t *testing.T) Snapshot {
			s := newSnapshot(t, fixtureTask("x"), fixtureTask("y"))
			s.Workers[0].Task.Writes, s.Workers[1].Task.Writes = first, second
			return s
		}
	}
	writes := func(paths ...string) func(*Snapshot) {
		return func(s *Snapshot) { s.Workers[0].Task.Writes = paths }
	}
	otherZone := time.FixedZone("zero", 0)

	for _, tc := range []struct {
		name string
		base func(*testing.T) Snapshot
		edit func(*Snapshot)
		want string // empty: valid
	}{
		{"run id of another time", accepted, func(s *Snapshot) { s.RunID = runlog.RunID(fixtureTime.Add(time.Hour)) }, "runId: prefix"},
		{"acceptedAt not UTC", accepted, func(s *Snapshot) { s.AcceptedAt = s.AcceptedAt.In(otherZone) }, "acceptedAt must be in UTC"},
		{"worker acceptedAt not UTC", accepted, func(s *Snapshot) { s.Workers[0].AcceptedAt = fixtureTime.In(otherZone) }, "worker[1]: acceptedAt must be in UTC"},
		{"no acceptedAt", accepted, func(s *Snapshot) { s.AcceptedAt = time.Time{} }, "acceptedAt must not be zero"},
		{"no updatedAt", accepted, func(s *Snapshot) { s.UpdatedAt = time.Time{} }, "updatedAt must not be zero"},
		{"no supervisor", accepted, func(s *Snapshot) { s.Supervisor = ProcessIdentity{} }, "supervisor pid and createTime must be positive"},
		{"no workers", accepted, func(s *Snapshot) { s.Workers = nil }, "at least one worker required"},
		{"no execution timeout", accepted, func(s *Snapshot) { s.Workers[0].ExecutionTimeout = "" }, "executionTimeout must not be empty"},
		{"accepted with a running worker", accepted, func(s *Snapshot) { s.Workers[0].State = WorkerRunning }, "must be queued in accepted"},
		{"accepted with an error", accepted, func(s *Snapshot) { s.Error = "boom" }, "accepted: error must be empty"},
		{"accepted marked terminal", accepted, func(s *Snapshot) { s.Terminal = true }, "accepted: terminal must be false"},
		{"prompt at the cap", accepted, func(s *Snapshot) { s.Workers[0].Task.Prompt = strings.Repeat("p", run.PromptCap) }, ""},
		{"prompt above the cap", accepted, func(s *Snapshot) { s.Workers[0].Task.Prompt = strings.Repeat("p", run.PromptCap+1) }, "prompt exceeds"},
		{"running", started, func(*Snapshot) {}, ""},
		{"running with nobody running", started, func(s *Snapshot) { s.Workers[0].State = WorkerQueued }, "at least one worker must be running or terminal"},
		{"running with a result", started, func(s *Snapshot) { s.Result = &run.Result{} }, "running: result must be nil"},
		{"running with an error", started, func(s *Snapshot) { s.Error = "boom" }, "running: error must be empty"},
		{"activity without a start", started, func(s *Snapshot) { s.Workers[0].StartedAt = nil }, "activity requires startedAt"},
		{"activity without a time", started, func(s *Snapshot) { s.Workers[0].Activity.LastEventAt = time.Time{} }, "activity lastEventAt must not be zero"},
		{"activity time not UTC", started, func(s *Snapshot) { s.Workers[0].Activity.LastEventAt = fixtureTime.In(otherZone) }, "activity lastEventAt must be in UTC"},
		{"negative tool calls", started, func(s *Snapshot) { s.Workers[0].Activity.ToolCalls = -1 }, "activity toolCalls must be >= 0"},
		{"completed", finished, func(*Snapshot) {}, ""},
		{"no outcome", finished, func(s *Snapshot) { s.Outcome = nil }, "outcome must be a defined non-usage value"},
		{"unknown outcome", finished, func(s *Snapshot) {
			bogus := contracts.Outcome("bogus")
			s.Outcome, s.Result.Outcome = &bogus, bogus
		}, "outcome must be a defined non-usage value"},
		{"status differs from state", finished, func(s *Snapshot) {
			failed := contracts.RunFailed
			s.Status = &failed
		}, "status must equal state"},
		{"worker result differs from its state", finished, func(s *Snapshot) { s.Workers[0].Result.Status = pi.StatusError }, "result.status must equal worker state"},
		{"finished before accepted", finished, func(s *Snapshot) {
			early := fixtureTime.Add(-time.Hour)
			s.Workers[0].FinishedAt = &early
		}, "finishedAt must be >= acceptedAt"},
		{"result status differs from state", finished, func(s *Snapshot) { s.Result.Status = contracts.RunFailed }, "result.status mismatch with snapshot state"},
		{"finished before started", finished, func(s *Snapshot) {
			late := s.UpdatedAt.Add(time.Second)
			s.Workers[0].StartedAt = &late
		}, "finishedAt must be >= acceptedAt"},
		{"finished after the last update", finished, func(s *Snapshot) { s.UpdatedAt = s.AcceptedAt }, "finishedAt must be <= updatedAt"},
		{"blank write path", accepted, writes("   "), "write path must not be empty"},
		{"write path is the workspace", accepted, writes("."), "write path must not resolve to ."},
		{"absolute write path", accepted, writes("/tmp/x"), "write path must be relative"},
		{"write path leaves the workspace", accepted, writes("../x"), "write path must not contain .. segment"},
		{"unclean write path", accepted, writes("src/../x"), "write path must be clean"},
		{"duplicate write path", accepted, writes("x", "x"), "duplicate write path"},
		{"nobody declares", twoWorkers(nil, nil), func(s *Snapshot) {
			s.Workers[0].Task.WritesDeclared, s.Workers[1].Task.WritesDeclared = false, false
		}, ""},
		{"only one declares", twoWorkers([]string{"x"}, nil), func(s *Snapshot) { s.Workers[1].Task.WritesDeclared = false },
			"worker[2]: declared no writes while another worker declared: the declaration is all-or-none"},
		{"two workers write one path", twoWorkers([]string{"s"}, []string{"s"}), func(*Snapshot) {}, "overlap"},
		{"one writes inside the other", twoWorkers([]string{"src"}, []string{"src/a"}), func(*Snapshot) {}, "overlap"},
		{"sibling paths", twoWorkers([]string{"src/a"}, []string{"src/ab"}), func(*Snapshot) {}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := tc.base(t)
			tc.edit(&s)
			err := s.Validate()
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("Validate = %v, want valid", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("Validate = %v, want %q", err, tc.want)
			}
		})
	}
}

// The overlap search is quadratic and its report unbounded, so both are capped.
func TestValidateCapsTheOverlapCheck(t *testing.T) {
	paths := func(n int) []string {
		all := make([]string, n)
		for i := range all {
			all[i] = fmt.Sprintf("out/file-%05d", i)
		}
		return all
	}
	s := newSnapshot(t, fixtureTask("out"), fixtureTask("b"))

	s.Workers[1].Task.Writes = paths(12)
	err := s.Validate()
	if err == nil {
		t.Fatal("Validate accepted overlapping writes")
	}
	entries := strings.Split(err.Error(), "; ")
	if len(entries) != 11 || strings.Count(err.Error(), "overlap") != 11 || entries[10] != "... and more overlaps" {
		t.Fatalf("Validate = %v, want ten overlaps and a marker", err)
	}

	s.Workers[1].Task.Writes = paths(run.MaxDeclaredWritePaths)
	err = s.Validate()
	want := fmt.Sprintf("at most %d allowed", run.MaxDeclaredWritePaths)
	if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "overlap") {
		t.Fatalf("Validate = %.200v, want %q and no overlap search", err, want)
	}
}
