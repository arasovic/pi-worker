package run

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/admission"
	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/pi"
)

// holdSlot takes the only slot of gate and returns its release.
func holdSlot(t *testing.T, gate *admission.Gate) (release func()) {
	t.Helper()
	lease, err := queueTicket(t, gate, "blocker").Wait(context.Background())
	if err != nil {
		t.Fatalf("take the slot: %v", err)
	}
	release = func() {
		if err := lease.Release(); err != nil {
			t.Errorf("release the slot: %v", err)
		}
	}
	t.Cleanup(release)
	return release
}

// wantSlotFree checks that the run left no ticket or lease behind.
func wantSlotFree(t *testing.T, gate *admission.Gate) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	lease, err := queueTicket(t, gate, "probe").Wait(ctx)
	if err != nil {
		t.Fatalf("the queue is still held: %v", err)
	}
	if err := lease.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestExecutionClockStartsWithTheLease(t *testing.T) {
	gate := openGate(t, 1)
	release := holdSlot(t, gate)
	started := make(chan time.Time, 1)
	worker := workerFunc(func(ctx context.Context, req pi.WorkerRequest) pi.WorkerResult {
		deadline, _ := ctx.Deadline()
		started <- deadline
		return completed(req)
	})
	done := start(context.Background(), New(worker, preparedAdmission(t, gate, time.Now(), 1)), validRequest("a"))
	select {
	case <-started:
		t.Fatal("the worker started while another run held the slot")
	case <-time.After(50 * time.Millisecond):
	}

	releasedAt := time.Now()
	release()

	if deadline := receive(t, started); deadline.Before(releasedAt.Add(time.Hour)) {
		t.Errorf("deadline = %v, want an hour after the slot was free at %v", deadline, releasedAt)
	}
	if got := receive(t, done); got.err != nil {
		t.Fatal(got.err)
	}
	wantSlotFree(t, gate)
}

// Tickets are taken for all tasks at once, so a run that queues later cannot
// slip in between two tasks.
func TestLaterRunWaitsBehindEveryTask(t *testing.T) {
	gate := openGate(t, 1)
	started := make(chan int, 2)
	release := []chan struct{}{make(chan struct{}), make(chan struct{})}
	worker := workerFunc(func(_ context.Context, req pi.WorkerRequest) pi.WorkerResult {
		started <- req.WorkerID
		<-release[req.WorkerID-1]
		return completed(req)
	})
	accepted := preparedAdmission(t, gate, time.Now(), 2)
	later := queueTicket(t, gate, "later")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	turn := make(chan error, 1)
	go func() {
		lease, err := later.Wait(ctx)
		if err == nil {
			err = lease.Release()
		}
		turn <- err
	}()
	done := start(context.Background(), New(worker, accepted), validRequest("a", "b"))

	for i := range 2 {
		if got := receive(t, started); got != i+1 {
			t.Fatalf("worker %d started, want %d", got, i+1)
		}
		select {
		case err := <-turn:
			t.Fatalf("the later run got its turn during task %d: %v", i+1, err)
		default:
		}
		close(release[i])
	}

	if err := receive(t, turn); err != nil {
		t.Errorf("later run: %v", err)
	}
	if got := receive(t, done); got.err != nil || got.result.Status != contracts.RunCompleted {
		t.Errorf("status = %q, %v, want completed", got.result.Status, got.err)
	}
}

func TestQueuedTaskThatNeverGetsItsTurn(t *testing.T) {
	for _, test := range []struct {
		name string
		// left is how much of the queue budget remains at acceptance.
		left   time.Duration
		cancel bool
		status contracts.RunStatus
		tasks  []pi.Status
	}{
		{name: "budget already spent", left: -time.Second,
			status: contracts.RunTimedOut, tasks: []pi.Status{pi.StatusTimedOut, pi.StatusTimedOut}},
		{name: "budget spent behind the first task", left: time.Second,
			status: contracts.RunPartial, tasks: []pi.Status{pi.StatusCompleted, pi.StatusTimedOut}},
		{name: "run cancelled while queued", left: QueueBudget, cancel: true,
			status: contracts.RunCancelled, tasks: []pi.Status{pi.StatusCancelled, pi.StatusCancelled}},
	} {
		t.Run(test.name, func(t *testing.T) {
			gate := openGate(t, 1)
			acceptedAt := time.Now().Add(test.left - QueueBudget)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			release := func() {}
			if test.cancel {
				release = holdSlot(t, gate)
			}
			// The first task outlasts the budget of the second.
			worker := workerFunc(func(_ context.Context, req pi.WorkerRequest) pi.WorkerResult {
				time.Sleep(time.Until(acceptedAt.Add(QueueBudget + 100*time.Millisecond)))
				return completed(req)
			})
			done := start(ctx, New(worker, preparedAdmission(t, gate, acceptedAt, 2)), validRequest("a", "b"))
			if test.cancel {
				time.Sleep(50 * time.Millisecond) // let both tasks queue
				cancel()
			}

			got := receive(t, done)

			if got.err != nil || got.result.Status != test.status {
				t.Fatalf("status = %q, %v, want %q", got.result.Status, got.err, test.status)
			}
			for i, w := range got.result.Workers {
				if w.Status != test.tasks[i] || w.Model != "acme/m-1" {
					t.Errorf("task %d = %q with model %q, want %q", i+1, w.Status, w.Model, test.tasks[i])
				}
				if w.Status != pi.StatusCompleted && (!strings.HasPrefix(w.Error, "admission wait: ") || w.StartedAt != nil || w.FinishedAt == nil) {
					t.Errorf("task %d that never ran = %+v", i+1, w)
				}
			}
			release()
			wantSlotFree(t, gate)
		})
	}
}

func TestReleaseFailureIsReturnedWithTheResult(t *testing.T) {
	root := t.TempDir()
	gate, err := admission.Open(root, 1)
	if err != nil {
		t.Fatal(err)
	}
	worker := workerFunc(func(_ context.Context, req pi.WorkerRequest) pi.WorkerResult {
		if err := os.WriteFile(filepath.Join(root, "state.json"), []byte("{broken"), 0o600); err != nil {
			t.Error(err)
		}
		return completed(req)
	})

	result, err := New(worker, preparedAdmission(t, gate, time.Now(), 1)).Run(context.Background(), validRequest("a"))

	if result.Status != contracts.RunCompleted || len(result.Workers) != 1 {
		t.Errorf("result = %+v, want the completed run", result)
	}
	if err == nil || !strings.Contains(err.Error(), "admission release task 1: ") || !strings.Contains(err.Error(), "load admission state") {
		t.Errorf("error = %v, want the failed release of task 1", err)
	}
}
