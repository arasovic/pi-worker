//go:build darwin || linux

package supervisor

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/runlog"
)

type workerFunc func(pi.WorkerRequest) pi.WorkerResult

func (f workerFunc) Run(_ context.Context, req pi.WorkerRequest) pi.WorkerResult { return f(req) }

func completed(req pi.WorkerRequest) pi.WorkerResult {
	return pi.WorkerResult{Model: req.Model, Status: pi.StatusCompleted, Explanation: "done"}
}

// launching reports pids[id] as the launch of worker id and completes it.
func launching(pids map[int]int) workerFunc {
	return func(req pi.WorkerRequest) pi.WorkerResult {
		if pid, ok := pids[req.WorkerID]; ok {
			req.OnProcessStart(req.WorkerID, pid)
		}
		return completed(req)
	}
}

// acceptedRun is a run that was just accepted, ready for runWith.
func acceptedRun(t *testing.T, edit func(*Request)) startResult {
	t.Helper()
	req := tempRootsRequest(t)
	req.AcceptedAt = time.Now().UTC().Truncate(time.Second)
	req.RunID = runlog.RunID(req.AcceptedAt)
	req.Workspace = t.TempDir()
	req.Verify = nil
	if edit != nil {
		edit(&req)
	}
	prep, err := prepare(req)
	if err != nil {
		t.Fatal(err)
	}
	return startResult{request: req, preparation: prep, accepted: true}
}

// terminal loads the stored snapshot, which Load validates.
func terminal(t *testing.T, stored startResult) snapshot.Snapshot {
	t.Helper()
	snap, err := stored.preparation.store.Load(stored.request.RunID)
	if err != nil || !snap.Terminal || snap.Result == nil || snap.Outcome == nil {
		t.Fatalf("stored snapshot = %+v, %v, want a terminal one with a result", snap, err)
	}
	return snap
}

func TestRunWithStoresTheTerminalSnapshot(t *testing.T) {
	// The failed verification makes the outcome differ from a completed one.
	stored := acceptedRun(t, func(req *Request) { req.Verify = []string{"false"} })
	req := stored.request
	var mu sync.Mutex
	var ran []int
	worker := workerFunc(func(task pi.WorkerRequest) pi.WorkerResult {
		mu.Lock()
		ran = append(ran, task.WorkerID)
		mu.Unlock()
		task.OnProcessStart(task.WorkerID, os.Getpid())
		task.OnActivity(task.WorkerID, pi.Activity{LastEventAt: time.Now().UTC(), LastTool: "bash", ToolCalls: 3})
		return completed(task)
	})
	if err := newServer(os.Stderr).runWith(context.Background(), worker, stored); err != nil {
		t.Fatalf("runWith: %v", err)
	}

	slices.Sort(ran)
	if !slices.Equal(ran, []int{1, 2}) {
		t.Errorf("workers run = %v, want 1 and 2", ran)
	}
	snap := terminal(t, stored)
	if snap.State != snapshot.RunCompleted || *snap.Status != contracts.RunCompleted {
		t.Errorf("state = %q, status = %q, want completed", snap.State, *snap.Status)
	}
	if want := contracts.RunOutcome(run.RunFailure(*snap.Result)); *snap.Outcome != want || want == contracts.OutcomeCompleted {
		t.Errorf("outcome = %q, want the failed verification %q", *snap.Outcome, want)
	}
	if snap.Result.Status != *snap.Status || snap.Result.Outcome != *snap.Outcome {
		t.Errorf("result says %q/%q, snapshot %q/%q", snap.Result.Status, snap.Result.Outcome, *snap.Status, *snap.Outcome)
	}
	if want := (run.Worktree{Path: req.Worktree.Path, Branch: req.Worktree.Branch}); snap.Result.Worktree == nil || *snap.Result.Worktree != want {
		t.Errorf("result.worktree = %+v, want %+v", snap.Result.Worktree, want)
	}
	for i, w := range snap.Workers {
		if w.State != snapshot.WorkerCompleted || w.Result == nil || w.Result.Model != req.Tasks[i].Model ||
			w.StartedAt == nil || w.FinishedAt == nil || w.Process == nil || w.Process.PID != os.Getpid() ||
			w.Activity == nil || w.Activity.ToolCalls != 3 {
			t.Errorf("worker %d = %+v, want its result, launch and activity", i+1, w)
		}
	}
	record, err := os.ReadFile(filepath.Join(req.BackgroundRoot, req.RunID, "record.jsonl"))
	lines := strings.Split(strings.TrimSpace(string(record)), "\n")
	if err != nil || !strings.Contains(lines[0], `"event":"start"`) || !strings.Contains(lines[len(lines)-1], `"event":"finish"`) {
		t.Errorf("record = %q, %v, want a start line and a finish line", record, err)
	}
	requireNoTickets(t, req.AdmissionRoot)
}

func TestRunWithStoresAPartialRun(t *testing.T) {
	stored := acceptedRun(t, nil)
	worker := workerFunc(func(task pi.WorkerRequest) pi.WorkerResult {
		result := completed(task)
		if task.WorkerID == 2 {
			result.Status = pi.StatusFailed
		}
		return result
	})
	if err := newServer(os.Stderr).runWith(context.Background(), worker, stored); err != nil {
		t.Fatalf("runWith: %v", err)
	}
	snap := terminal(t, stored)
	if snap.State != snapshot.RunPartial || *snap.Outcome != contracts.OutcomePartial ||
		snap.Workers[0].State != snapshot.WorkerCompleted || snap.Workers[1].State != snapshot.WorkerFailed {
		t.Errorf("snapshot = %+v, want a partial run with worker 2 failed", snap)
	}
	requireNoTickets(t, stored.request.AdmissionRoot)
}

// The clock can be set back while a run goes on. The snapshot is stored all the
// same, or the result would be lost.
func TestRunWithAClockThatWasSetBack(t *testing.T) {
	stored := acceptedRun(t, func(req *Request) {
		req.AcceptedAt = req.AcceptedAt.Add(time.Hour)
		req.RunID = runlog.RunID(req.AcceptedAt)
	})
	if err := newServer(os.Stderr).runWith(context.Background(), launching(map[int]int{1: os.Getpid()}), stored); err != nil {
		t.Fatalf("runWith: %v", err)
	}
	snap := terminal(t, stored)
	if snap.State != snapshot.RunCompleted || snap.Workers[0].StartedAt == nil {
		t.Errorf("snapshot = %+v, want a completed run with its launch", snap)
	}
}

// The controller's error is the only line that says what was wrong with a
// mistyped --verify command.
func TestRunWithKeepsTheControllerError(t *testing.T) {
	const missing = "pi-worker-test-no-such-verify-command"
	_, lookErr := exec.LookPath(missing)
	if lookErr == nil {
		t.Fatalf("%s resolves", missing)
	}
	stored := acceptedRun(t, func(req *Request) { req.Verify = []string{missing} })
	if err := newServer(os.Stderr).runWith(context.Background(), workerFunc(completed), stored); err == nil {
		t.Fatal("runWith = nil, want the controller error")
	}
	if got, want := terminal(t, stored).Error, "verification: "+lookErr.Error(); got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
}

// A process that could not be identified fails the run as an internal error,
// and keeps what the workers produced.
func TestRunWithFailsARunWithAnUnidentifiedWorker(t *testing.T) {
	const badPID = 1 << 30
	server := newServer(os.Stderr)
	server.identify = func(pid int) (snapshot.ProcessIdentity, error) {
		if pid == badPID {
			return snapshot.ProcessIdentity{}, errors.New("process table cannot answer")
		}
		return snapshot.IdentifyProcess(pid)
	}
	stored := acceptedRun(t, nil)
	if err := server.runWith(context.Background(), launching(map[int]int{1: badPID, 2: os.Getpid()}), stored); err == nil {
		t.Fatal("runWith = nil, want the identity failure")
	}
	snap := terminal(t, stored)
	if *snap.Outcome != contracts.OutcomeInternalError || contracts.OutcomeExitCode(*snap.Outcome) != 9 {
		t.Errorf("outcome = %q, want an internal error with exit code 9", *snap.Outcome)
	}
	if !strings.Contains(snap.Error, "worker 1") || len(snap.Result.Workers) != 2 || snap.Result.Changes == nil {
		t.Errorf("error = %q, result = %+v, want worker 1 named and the results kept", snap.Error, snap.Result)
	}
	if snap.Workers[0].Process != nil || snap.Workers[1].Process == nil {
		t.Errorf("processes = %v and %v, want only worker 2's", snap.Workers[0].Process, snap.Workers[1].Process)
	}
}

// A running snapshot that cannot be stored is reported and costs the run
// nothing.
func TestRunWithReportsAnUnstoredRunningSnapshot(t *testing.T) {
	stored := acceptedRun(t, nil)
	path := snapshotPath(stored.request)
	worker := workerFunc(func(task pi.WorkerRequest) pi.WorkerResult {
		if task.WorkerID != 1 {
			return completed(task)
		}
		// A directory in the snapshot's place makes the store refuse it.
		aside := path + ".aside"
		if err := errors.Join(os.Rename(path, aside), os.Mkdir(path, 0o700)); err != nil {
			t.Error(err)
		}
		task.OnProcessStart(1, os.Getpid())
		if err := errors.Join(os.Remove(path), os.Rename(aside, path)); err != nil {
			t.Error(err)
		}
		return completed(task)
	})
	var stderr strings.Builder
	if err := newServer(&stderr).runWith(context.Background(), worker, stored); err != nil {
		t.Fatalf("runWith: %v", err)
	}
	snap := terminal(t, stored)
	if *snap.Outcome != contracts.OutcomeCompleted || snap.Workers[0].Process == nil {
		t.Errorf("outcome = %q, worker 1 process = %v, want a completed run with its launch", *snap.Outcome, snap.Workers[0].Process)
	}
	if !strings.Contains(stderr.String(), "persist running snapshot for worker 1") {
		t.Errorf("stderr = %q, want the failure to store", stderr.String())
	}
}

// A controller result that cannot make a snapshot still ends the run as failed,
// because nobody else can finish it.
func TestSettleStoresAFailedRunWithoutAUsableResult(t *testing.T) {
	stored := acceptedRun(t, nil)
	live := newLiveRun(stored.preparation.store, stored.preparation.snapshot, snapshot.IdentifyProcess)
	live.processStarted(1, os.Getpid())
	err := live.settle(snapshot.Ending{At: time.Now().UTC()}, nil)
	if err == nil || !strings.Contains(err.Error(), "build terminal snapshot") {
		t.Fatalf("settle = %v, want the rejected result", err)
	}
	snap := terminal(t, stored)
	if snap.State != snapshot.RunFailed || !strings.Contains(snap.Error, "0 worker results for 2 workers") {
		t.Errorf("state = %q, error = %q, want failed with the cause", snap.State, snap.Error)
	}
	if snap.Workers[0].Process == nil {
		t.Error("worker 1 lost its observed launch")
	}
}

// What workers report is stored while they are still running.
func TestLiveRunStoresWhatWorkersReport(t *testing.T) {
	stored := acceptedRun(t, nil)
	live := newLiveRun(stored.preparation.store, stored.preparation.snapshot, snapshot.IdentifyProcess)
	load := func() snapshot.Snapshot {
		t.Helper()
		snap, err := stored.preparation.store.Load(stored.request.RunID)
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}
	worker := exec.Command("sleep", "30")
	if err := worker.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = worker.Process.Kill(); _ = worker.Wait() })

	live.processStarted(1, worker.Process.Pid)
	running := load()
	first, second := running.Workers[0], running.Workers[1]
	if running.State != snapshot.RunRunning || first.State != snapshot.WorkerRunning || first.StartedAt == nil ||
		first.Process == nil || first.Process.PID != worker.Process.Pid || first.Process.CreateTime == running.Supervisor.CreateTime {
		t.Fatalf("snapshot = %+v, want worker 1 running as its own process", running)
	}
	if second.State != snapshot.WorkerQueued || second.Process != nil || second.StartedAt != nil {
		t.Errorf("worker 2 = %+v, want queued", second)
	}

	seen := time.Now().UTC().Truncate(time.Second)
	live.activity(2, pi.Activity{LastEventAt: seen, ToolCalls: 1})
	live.activity(1, pi.Activity{LastEventAt: seen, LastTool: "bash", ToolCalls: 3})
	got := load()
	if a := got.Workers[0].Activity; a == nil || a.ToolCalls != 3 || a.LastTool != "bash" || !a.LastEventAt.Equal(seen) {
		t.Errorf("worker 1 activity = %+v, want the report", a)
	}
	if got.Workers[1].Activity != nil || got.UpdatedAt.Equal(running.UpdatedAt) {
		t.Errorf("updatedAt = %v, worker 2 = %+v, want a newer snapshot and worker 2 untouched", got.UpdatedAt, got.Workers[1])
	}

	// A report that cannot be stored is dropped without failing the run.
	if err := os.RemoveAll(filepath.Join(stored.request.BackgroundRoot, stored.request.RunID)); err != nil {
		t.Fatal(err)
	}
	live.activity(1, pi.Activity{LastEventAt: seen, ToolCalls: 4})
	if failed := append(live.identityFailures(), live.persistFailures()...); len(failed) != 0 {
		t.Errorf("failures = %v, want none", failed)
	}
}
