//go:build darwin || linux

package run

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/admission"
	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/pi"
)

// admissionOrderWorker is a minimal scripted worker for admission-order
// tests: it reports when each worker starts, blocks until the test
// releases that worker or its context ends, and records the outcome as
// completed with a done-<workerID> explanation on release, or as
// timed-out/cancelled using the existing Pi statuses when the context
// ends first.
type admissionOrderWorker struct {
	started  chan int
	releases map[int]<-chan struct{}
}

func (w *admissionOrderWorker) Run(ctx context.Context, req pi.WorkerRequest) pi.WorkerResult {
	w.started <- req.WorkerID
	workerID := strconv.Itoa(req.WorkerID)
	select {
	case <-w.releases[req.WorkerID]:
		return pi.WorkerResult{Model: req.Model, Status: pi.StatusCompleted, Explanation: "done-" + workerID}
	case <-ctx.Done():
		if ctx.Err() == context.DeadlineExceeded {
			return pi.WorkerResult{Model: req.Model, Status: pi.StatusTimedOut}
		}
		return pi.WorkerResult{Model: req.Model, Status: pi.StatusCancelled}
	}
}

// prepareOne prepares a one-request batch in gate and returns its ticket.
func prepareOne(gate *admission.Gate, req admission.Request) (*admission.QueueTicket, error) {
	tickets, err := gate.Prepare([]admission.Request{req})
	if err != nil {
		return nil, err
	}
	return tickets[0], nil
}

func TestControllerPreparedAdmissionStartsExecutionClockAfterLease(t *testing.T) {
	t.Setenv(runMarkerEnv, "")
	gate, err := admission.Open(t.TempDir(), 1)
	if err != nil {
		t.Fatalf("open gate: %v", err)
	}
	// Hold the only lease so the controller's ticket has to queue.
	blocker, err := prepareOne(gate, admission.Request{RunID: "blocker", WorkerID: 1})
	if err != nil {
		t.Fatalf("enqueue blocker: %v", err)
	}
	blockerLease, err := blocker.Wait(context.Background())
	if err != nil {
		t.Fatalf("wait blocker: %v", err)
	}
	t.Cleanup(func() { blockerLease.Release() })

	worker := newScriptedWorker()
	executionTimeout := 5 * time.Minute
	controller := New(worker, preparedAdmission(t, gate, "run-1", time.Now(), executionTimeout, 1))

	runDone := make(chan struct{})
	var result Result
	var runErr error
	go func() {
		defer close(runDone)
		result, runErr = controller.Run(context.Background(), validRequest("task-1"))
	}()

	time.Sleep(300 * time.Millisecond)
	if worker.callCount() != 0 {
		t.Fatal("worker started while the blocker held the lease")
	}
	releasedAt := time.Now()
	if err := blockerLease.Release(); err != nil {
		t.Fatalf("release blocker lease: %v", err)
	}
	select {
	case <-runDone:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return")
	}
	if runErr != nil {
		t.Fatalf("Run returned error: %v", runErr)
	}
	if result.Status != contracts.RunCompleted || len(result.Workers) != 1 {
		t.Fatalf("result = %+v, want one completed worker", result)
	}
	deadline, ok := worker.contextsSeen()[0].Deadline()
	if !ok || deadline.Before(releasedAt.Add(executionTimeout)) {
		t.Fatalf("worker deadline = %v, want at least %v after the lease was free", deadline, executionTimeout)
	}

	// The task's lease did not remain.
	probe, err := prepareOne(gate, admission.Request{RunID: "probe", WorkerID: 1})
	if err != nil {
		t.Fatalf("enqueue probe: %v", err)
	}
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer probeCancel()
	probeLease, err := probe.Wait(probeCtx)
	if err != nil {
		t.Fatalf("probe wait: %v", err)
	}
	if err := probeLease.Release(); err != nil {
		t.Fatalf("release probe lease: %v", err)
	}
}

// TestControllerPreparedAdmissionKeepsLaterRunBehindAllTasks verifies that
// a later enqueued outsider ticket cannot obtain a lease until all of a
// controller's admitted tasks have completed and released their leases.
// With maxLive=1 the sequence is: blocker → task-1 → task-2 → outsider.
func TestControllerPreparedAdmissionKeepsLaterRunBehindAllTasks(t *testing.T) {
	t.Setenv(runMarkerEnv, "")
	type outsiderResult struct {
		lease *admission.Lease
		err   error
	}

	testCtx, testCancel := context.WithCancel(context.Background())

	// Step 1: gate with capacity 1.
	gate, err := admission.Open(t.TempDir(), 1)
	if err != nil {
		t.Fatalf("open gate: %v", err)
	}

	var (
		blockerLease       *admission.Lease
		outsiderTicket     *admission.QueueTicket
		outsiderCh         chan outsiderResult
		earlyOutsiderLease *admission.Lease
		probeTicket        *admission.QueueTicket
		probeLease         *admission.Lease
		runStarted         bool
	)
	runDone := make(chan struct{})

	t.Cleanup(func() {
		testCancel()
		if blockerLease != nil {
			blockerLease.Release()
		}
		if outsiderTicket != nil {
			outsiderTicket.Cancel()
		}
		if probeTicket != nil {
			probeTicket.Cancel()
		}
		if probeLease != nil {
			probeLease.Release()
		}
		if earlyOutsiderLease != nil {
			earlyOutsiderLease.Release()
		}
		if outsiderCh != nil {
			select {
			case res := <-outsiderCh:
				if res.lease != nil {
					res.lease.Release()
				}
			default:
			}
		}
		if runStarted {
			select {
			case <-runDone:
			case <-time.After(5 * time.Second):
			}
		}
	})

	// Step 2: acquire blocker lease so controller tickets queue behind it.
	blocker, err := prepareOne(gate, admission.Request{RunID: "blocker", WorkerID: 1})
	if err != nil {
		t.Fatalf("enqueue blocker: %v", err)
	}
	bl, err := blocker.Wait(context.Background())
	if err != nil {
		t.Fatalf("wait blocker: %v", err)
	}
	blockerLease = bl

	// Step 3: admitted controller with two tasks.
	relCh1 := make(chan struct{})
	relCh2 := make(chan struct{})
	worker := &admissionOrderWorker{
		started:  make(chan int, 2),
		releases: map[int]<-chan struct{}{1: relCh1, 2: relCh2},
	}
	// Preparing the tickets fixes the run's place in the queue.
	controller := New(worker, preparedAdmission(t, gate, "run-1", time.Now(), 5*time.Minute, 2))

	// Step 5: start Run in a goroutine.
	var result Result
	var runErr error
	runStarted = true
	go func() {
		defer close(runDone)
		result, runErr = controller.Run(testCtx, validRequest("task-1", "task-2"))
	}()

	// Enqueue a later outsider ticket and start its Wait concurrently.
	ot, err := prepareOne(gate, admission.Request{RunID: "outsider", WorkerID: 1})
	if err != nil {
		t.Fatalf("enqueue outsider: %v", err)
	}
	outsiderTicket = ot
	outsiderCh = make(chan outsiderResult, 1)
	go func() {
		octx, ocancel := context.WithTimeout(testCtx, 5*time.Second)
		defer ocancel()
		lease, err := outsiderTicket.Wait(octx)
		outsiderCh <- outsiderResult{lease, err}
	}()

	// Step 7: release blocker; controller tasks can now acquire leases.
	if err := blockerLease.Release(); err != nil {
		t.Fatalf("release blocker lease: %v", err)
	}

	// Step 8: receive first worker start; must be task-1.
	select {
	case id := <-worker.started:
		if id != 1 {
			t.Fatalf("first worker started = %d, want 1", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for first worker start")
	}

	// Outsider must not have been admitted while task-1 still holds the lease.
	select {
	case res := <-outsiderCh:
		earlyOutsiderLease = res.lease
		t.Fatalf("outsider result arrived during task-1: lease=%v, err=%v", res.lease, res.err)
	default:
	}

	// Step 9: close release-1 so task-1 finishes and releases its lease.
	close(relCh1)

	// Step 10: receive second worker start; must be task-2.
	select {
	case id := <-worker.started:
		if id != 2 {
			t.Fatalf("second worker started = %d, want 2", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for second worker start")
	}

	// Outsider must not have been admitted while task-2 holds the lease.
	select {
	case res := <-outsiderCh:
		earlyOutsiderLease = res.lease
		t.Fatalf("outsider result arrived during task-2: lease=%v, err=%v", res.lease, res.err)
	default:
	}

	// Step 11: close release-2 so task-2 finishes and releases its lease.
	close(relCh2)

	// Step 12: outsider can now be admitted after both tasks released.
	var or outsiderResult
	select {
	case or = <-outsiderCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for outsider result")
	}
	if or.err != nil {
		t.Fatalf("outsider Wait: %v", or.err)
	}
	if or.lease == nil {
		t.Fatal("outsider lease is nil")
	}
	if err := or.lease.Release(); err != nil {
		t.Fatalf("release outsider lease: %v", err)
	}

	// Step 13: wait for Controller result.
	select {
	case <-runDone:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return")
	}
	if runErr != nil {
		t.Fatalf("Run returned error: %v", runErr)
	}
	if result.Status != contracts.RunCompleted {
		t.Fatalf("status = %q, want %q", result.Status, contracts.RunCompleted)
	}
	if len(result.Workers) != 2 {
		t.Fatalf("workers = %d, want 2", len(result.Workers))
	}
	wantExplanations := []string{"done-1", "done-2"}
	for i, w := range result.Workers {
		if w.Explanation != wantExplanations[i] {
			t.Fatalf("worker %d explanation = %q, want %q", i, w.Explanation, wantExplanations[i])
		}
	}

	// Step 14: enqueue and wait on a final probe with a bounded context.
	probe, err := prepareOne(gate, admission.Request{RunID: "probe", WorkerID: 1})
	if err != nil {
		t.Fatalf("enqueue probe: %v", err)
	}
	probeTicket = probe
	pctx, pcancel := context.WithTimeout(testCtx, 5*time.Second)
	defer pcancel()
	pl, perr := probe.Wait(pctx)
	if perr != nil {
		t.Fatalf("probe wait: %v", perr)
	}
	probeLease = pl
	if err := probeLease.Release(); err != nil {
		t.Fatalf("release probe lease: %v", err)
	}
}

func TestControllerPreparedAdmissionQueueTimeoutAggregation(t *testing.T) {
	t.Setenv(runMarkerEnv, "")
	boundedProbe := func(t *testing.T, gate *admission.Gate) {
		t.Helper()
		tk, err := prepareOne(gate, admission.Request{RunID: "probe", WorkerID: 1})
		if err != nil {
			t.Fatalf("enqueue probe: %v", err)
		}
		pctx, pcancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer pcancel()
		pl, err := tk.Wait(pctx)
		if err != nil {
			t.Fatalf("probe wait: %v", err)
		}
		if err := pl.Release(); err != nil {
			t.Fatalf("release probe: %v", err)
		}
	}

	t.Run("all timed out", func(t *testing.T) {
		gate, err := admission.Open(t.TempDir(), 1)
		if err != nil {
			t.Fatalf("open gate: %v", err)
		}

		worker := newScriptedWorker()
		// Accepted so long ago that the queue budget is already spent.
		acceptedAt := time.Now().Add(-QueueBudget - time.Second)
		controller := New(worker, preparedAdmission(t, gate, "run-1", acceptedAt, 5*time.Minute, 2))

		result, runErr := controller.Run(context.Background(), validRequest("task-1", "task-2"))

		if runErr != nil {
			t.Fatalf("Run returned error: %v", runErr)
		}
		if result.Status != contracts.RunTimedOut {
			t.Fatalf("status = %q, want %q", result.Status, contracts.RunTimedOut)
		}
		if worker.callCount() != 0 {
			t.Fatalf("worker call count = %d, want 0", worker.callCount())
		}
		if len(result.Workers) != 2 {
			t.Fatalf("workers = %d, want 2", len(result.Workers))
		}
		for i, w := range result.Workers {
			if w.Status != pi.StatusTimedOut {
				t.Fatalf("worker %d status = %q, want %q", i+1, w.Status, pi.StatusTimedOut)
			}
			if w.Model != "acme/m-1" {
				t.Fatalf("worker %d model = %q, want %q", i+1, w.Model, "acme/m-1")
			}
		}

		boundedProbe(t, gate)
	})

	t.Run("completed and timed out is partial", func(t *testing.T) {
		gate, err := admission.Open(t.TempDir(), 1)
		if err != nil {
			t.Fatalf("open gate: %v", err)
		}

		// Three seconds of queue budget remain: task 1 gets the only lease and
		// holds it past the deadline, so task 2 times out in the queue.
		acceptedAt := time.Now().Add(-QueueBudget + 3*time.Second)
		calls := 0
		worker := &funcWorker{fn: func(_ context.Context, req pi.WorkerRequest) pi.WorkerResult {
			calls++
			time.Sleep(time.Until(acceptedAt.Add(QueueBudget + 500*time.Millisecond)))
			return pi.WorkerResult{Model: req.Model, Status: pi.StatusCompleted, Explanation: "done:" + req.Prompt}
		}}
		controller := New(worker, preparedAdmission(t, gate, "run-1", acceptedAt, 5*time.Minute, 2))

		result, runErr := controller.Run(context.Background(), validRequest("task-1", "task-2"))

		if runErr != nil {
			t.Fatalf("Run returned error: %v", runErr)
		}
		if result.Status != contracts.RunPartial {
			t.Fatalf("status = %q, want %q", result.Status, contracts.RunPartial)
		}
		if calls != 1 {
			t.Fatalf("worker call count = %d, want 1", calls)
		}
		if len(result.Workers) != 2 {
			t.Fatalf("workers = %d, want 2", len(result.Workers))
		}
		// Worker 1 completed.
		if result.Workers[0].Status != pi.StatusCompleted {
			t.Fatalf("worker 1 status = %q, want %q", result.Workers[0].Status, pi.StatusCompleted)
		}
		if result.Workers[0].Explanation != "done:task-1" {
			t.Fatalf("worker 1 explanation = %q, want %q", result.Workers[0].Explanation, "done:task-1")
		}
		// Worker 2 timed out.
		if result.Workers[1].Status != pi.StatusTimedOut {
			t.Fatalf("worker 2 status = %q, want %q", result.Workers[1].Status, pi.StatusTimedOut)
		}
		if result.Workers[1].Model != "acme/m-1" {
			t.Fatalf("worker 2 model = %q, want %q", result.Workers[1].Model, "acme/m-1")
		}

		boundedProbe(t, gate)
	})
}

// TestControllerPreparedAdmissionParentCancelCleansQueuedTickets verifies
// that cancelling the parent context while controller tasks are still queued
// behind a held blocker lease cancels every queued ticket out of the gate:
// the controller returns RunCancelled with cancelled worker results, the
// worker is never called, and a bounded probe afterwards proves both queued
// tickets were removed.
func TestControllerPreparedAdmissionParentCancelCleansQueuedTickets(t *testing.T) {
	t.Setenv(runMarkerEnv, "")
	parentCtx, parentCancel := context.WithCancel(context.Background())

	// Step 1: gate with capacity 1.
	gate, err := admission.Open(t.TempDir(), 1)
	if err != nil {
		t.Fatalf("open gate: %v", err)
	}

	// Step 2: acquire a blocker lease so controller tickets queue behind it.
	blocker, err := prepareOne(gate, admission.Request{RunID: "blocker", WorkerID: 1})
	if err != nil {
		t.Fatalf("enqueue blocker: %v", err)
	}
	blockerLease, err := blocker.Wait(context.Background())
	if err != nil {
		t.Fatalf("wait blocker: %v", err)
	}

	// Step 3: admitted controller with two tasks.
	worker := newScriptedWorker()
	controller := New(worker, preparedAdmission(t, gate, "run-1", time.Now(), 5*time.Minute, 2))

	// Step 5: start Run in a goroutine with the cancellable parent.
	runDone := make(chan struct{})
	var result Result
	var runErr error
	runStarted := false
	t.Cleanup(func() {
		parentCancel()
		if blockerLease != nil {
			blockerLease.Release()
		}
		if runStarted {
			select {
			case <-runDone:
			case <-time.After(5 * time.Second):
			}
		}
	})
	go func() {
		defer close(runDone)
		result, runErr = controller.Run(parentCtx, validRequest("task-1", "task-2"))
	}()
	runStarted = true

	// Give both tasks time to reach the queue. The outcome is the same if
	// they have not.
	time.Sleep(300 * time.Millisecond)

	// No worker may have been called while both tasks are still queued.
	if worker.callCount() != 0 {
		t.Fatalf("worker call count = %d, want 0 while queued", worker.callCount())
	}

	// Step 7: cancel the parent; queued waits end and tickets are removed.
	parentCancel()

	// Step 8: wait for Run with a guard.
	select {
	case <-runDone:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after parent cancel")
	}
	if runErr != nil {
		t.Fatalf("Run returned error: %v", runErr)
	}
	if result.Status != contracts.RunCancelled {
		t.Fatalf("status = %q, want %q", result.Status, contracts.RunCancelled)
	}
	if worker.callCount() != 0 {
		t.Fatalf("worker call count = %d, want 0", worker.callCount())
	}
	if len(result.Workers) != 2 {
		t.Fatalf("workers = %d, want 2", len(result.Workers))
	}
	for i, w := range result.Workers {
		if w.Model != "acme/m-1" {
			t.Fatalf("worker %d model = %q, want %q", i+1, w.Model, "acme/m-1")
		}
		if w.Status != pi.StatusCancelled {
			t.Fatalf("worker %d status = %q, want %q", i+1, w.Status, pi.StatusCancelled)
		}
	}

	// Step 9: release blocker; probe proves both queued tickets were removed.
	if err := blockerLease.Release(); err != nil {
		t.Fatalf("release blocker lease: %v", err)
	}
	probe, err := prepareOne(gate, admission.Request{RunID: "probe", WorkerID: 1})
	if err != nil {
		t.Fatalf("enqueue probe: %v", err)
	}
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer probeCancel()
	probeLease, err := probe.Wait(probeCtx)
	if err != nil {
		t.Fatalf("probe wait: %v", err)
	}
	if err := probeLease.Release(); err != nil {
		t.Fatalf("release probe lease: %v", err)
	}
}

// TestControllerPreparedAdmissionSurfacesReleaseFailure verifies that a
// failure releasing a task's lease after its worker has already completed
// is surfaced honestly: the result still reports the worker's completed
// outcome, proving the worker ran before the release failed, while the
// separately returned error carries the internal cleanup failure. The
// worker replaces the gate's state.json with malformed JSON during
// execution, so the deferred lease Release — which reloads the gate state
// — fails after the worker has settled. The root is test-scoped, so the
// intentionally corrupt ticket state is removed by t.TempDir cleanup.
func TestControllerPreparedAdmissionSurfacesReleaseFailure(t *testing.T) {
	t.Setenv(runMarkerEnv, "")
	// A real gate rooted at a test-scoped temp dir, with capacity one.
	root := t.TempDir()
	gate, err := admission.Open(root, 1)
	if err != nil {
		t.Fatalf("open gate: %v", err)
	}

	// The worker corrupts the gate's durable state file while it runs:
	// the deferred Release then reloads the state, hits the malformed
	// JSON, and fails — after this worker already completed.
	worker := mutate(func(dir string) error {
		return os.WriteFile(filepath.Join(root, "state.json"), []byte("{definitely not valid json"), 0o600)
	})

	acceptedAt := time.Now()
	controller := New(worker, preparedAdmission(t, gate, "run-1", acceptedAt, 5*time.Minute, 1))

	result, runErr := controller.Run(context.Background(), validRequest("task-1"))

	// The worker ran and completed before the release failed, so the
	// result must still carry its completed outcome.
	if len(result.Workers) != 1 {
		t.Fatalf("workers = %d, want 1", len(result.Workers))
	}
	if result.Workers[0].Status != pi.StatusCompleted {
		t.Fatalf("worker status = %q, want %q", result.Workers[0].Status, pi.StatusCompleted)
	}
	if result.Status != contracts.RunCompleted {
		t.Fatalf("status = %q, want %q", result.Status, contracts.RunCompleted)
	}

	// The returned error honestly carries the internal cleanup failure:
	// it names the failed release of task 1 and the state-load/JSON
	// failure produced by reloading the corrupt state.
	if runErr == nil {
		t.Fatal("Run returned nil error; the release failure must be surfaced")
	}
	if !strings.Contains(runErr.Error(), "admission release task 1") {
		t.Fatalf("Run error = %q, want it to name the failed task 1 release", runErr.Error())
	}
	if !strings.Contains(runErr.Error(), "load admission state") {
		t.Fatalf("Run error = %q, want the state-load/JSON failure from reloading the corrupt state", runErr.Error())
	}
}

// TestControllerPreparedAdmissionStartsFreshVerificationClock verifies that
// verification gets a full execution timeout of its own, counted from after the
// workers settled.
func TestControllerPreparedAdmissionStartsFreshVerificationClock(t *testing.T) {
	t.Setenv(runMarkerEnv, "")
	gate, err := admission.Open(t.TempDir(), 1)
	if err != nil {
		t.Fatalf("open gate: %v", err)
	}
	var workerDeadline, returnedAt time.Time
	worker := &funcWorker{fn: func(ctx context.Context, req pi.WorkerRequest) pi.WorkerResult {
		workerDeadline, _ = ctx.Deadline()
		time.Sleep(100 * time.Millisecond)
		returnedAt = time.Now()
		return pi.WorkerResult{Model: req.Model, Status: pi.StatusCompleted}
	}}
	verifier := &scriptedVerifier{result: Verification{Argv: []string{"go", "test", "./..."}}}
	executionTimeout := 7 * time.Minute
	controller := New(worker,
		preparedAdmission(t, gate, "run-1", time.Now(), executionTimeout, 1),
		WithVerifier(verifier))
	req := validRequest("task-1")
	req.Verify = []string{"go", "test", "./..."}

	result, runErr := controller.Run(context.Background(), req)
	if runErr != nil {
		t.Fatalf("Run returned error: %v", runErr)
	}
	if result.Verification == nil || verifier.callCount() != 1 {
		t.Fatalf("verification = %#v after %d calls, want one verification", result.Verification, verifier.callCount())
	}
	deadline, ok := verifier.ctxs[0].Deadline()
	if !ok || deadline.Before(returnedAt.Add(executionTimeout)) {
		t.Fatalf("verifier deadline = %v, want %v after the worker returned", deadline, executionTimeout)
	}
	if !deadline.After(workerDeadline) {
		t.Fatalf("verifier deadline = %v reuses the worker deadline %v", deadline, workerDeadline)
	}
}
