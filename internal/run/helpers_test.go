package run

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/admission"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/testutil/gitenv"
)

// TestMain isolates git from the host's configuration and repository and fails
// the run when a test leaves the run marker changed.
func TestMain(m *testing.M) {
	gitenv.UnsetRepository()
	// A home that does not exist, because helper processes run this too and
	// some run without a usable TMPDIR.
	os.Setenv("HOME", "/nonexistent")
	os.Setenv("XDG_CONFIG_HOME", "/nonexistent")
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	original, wasSet := os.LookupEnv(runMarkerEnv)

	code := m.Run()

	current, isSet := os.LookupEnv(runMarkerEnv)
	if code == 0 && (wasSet != isSet || original != current) {
		fmt.Fprintln(os.Stderr, "a test left PI_WORKER_RUN changed; call t.Setenv(runMarkerEnv, \"\") before running a controller")
		os.Exit(1)
	}
	os.Exit(code)
}

// waitLimit ends a wait that should be over long before it. The queue syncs
// every change to disk, which takes seconds on a busy machine.
const waitLimit = time.Minute

// workerFunc is a pi.Worker that runs a function.
type workerFunc func(context.Context, pi.WorkerRequest) pi.WorkerResult

func (f workerFunc) Run(ctx context.Context, req pi.WorkerRequest) pi.WorkerResult {
	return f(ctx, req)
}

func completed(req pi.WorkerRequest) pi.WorkerResult {
	return pi.WorkerResult{Model: req.Model, Status: pi.StatusCompleted, Explanation: "done:" + req.Prompt}
}

var succeed = workerFunc(func(_ context.Context, req pi.WorkerRequest) pi.WorkerResult { return completed(req) })

func validRequest(prompts ...string) Request {
	tasks := make([]Task, len(prompts))
	for i, prompt := range prompts {
		tasks[i] = Task{Prompt: prompt, Model: "acme/m-1"}
	}
	return Request{Tasks: tasks, Workspace: "/workspace"}
}

func declaredPaths(paths ...string) WriteDeclaration {
	return WriteDeclaration{Declared: true, Paths: paths}
}

func openGate(t *testing.T, limit int) *admission.Gate {
	t.Helper()
	gate, err := admission.Open(t.TempDir(), limit, func(string, admission.OwnerIdentity) bool { return true })
	if err != nil {
		t.Fatalf("open gate: %v", err)
	}
	return gate
}

func queueTicket(t *testing.T, gate *admission.Gate, runID string) *admission.QueueTicket {
	t.Helper()
	tickets, err := gate.Prepare([]admission.Request{{RunID: runID, WorkerID: 1}})
	if err != nil {
		t.Fatalf("enqueue %s: %v", runID, err)
	}
	return tickets[0]
}

func preparedAdmission(t *testing.T, gate *admission.Gate, acceptedAt time.Time, tasks int) Admission {
	t.Helper()
	t.Setenv(runMarkerEnv, "")
	runID := fmt.Sprintf("%s-%d", t.Name(), os.Getpid())
	requests := make([]admission.Request, tasks)
	for i := range requests {
		requests[i] = admission.Request{RunID: runID, WorkerID: i + 1}
	}
	tickets, err := gate.Prepare(requests)
	if err != nil {
		t.Fatalf("prepare admission: %v", err)
	}
	return Admission{RunID: runID, AcceptedAt: acceptedAt, ExecutionTimeout: time.Hour, Tickets: tickets}
}

// admitted prepares a queue of its own that starts every task at once.
func admitted(t *testing.T, tasks int) Admission {
	t.Helper()
	return preparedAdmission(t, openGate(t, MaxTasks), time.Now(), tasks)
}

func runAdmitted(t *testing.T, ctx context.Context, worker pi.Worker, req Request) (Result, error) {
	t.Helper()
	return New(worker, admitted(t, len(req.Tasks))).Run(ctx, req)
}

type outcome struct {
	result Result
	err    error
}

// start runs the controller in the background.
func start(ctx context.Context, controller *Controller, req Request) <-chan outcome {
	done := make(chan outcome, 1)
	go func() {
		result, err := controller.Run(ctx, req)
		done <- outcome{result, err}
	}()
	return done
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(waitLimit):
		t.Fatal("timed out waiting")
		panic("unreachable")
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Error(err)
	}
}

// newRepo returns a repository with a.txt and b.txt committed.
func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "a.txt", "a\n")
	write(t, dir, "b.txt", "b\n")
	git(t, dir, "init", "-q")
	git(t, dir, "config", "user.email", "test@pi-worker")
	git(t, dir, "config", "user.name", "pi-worker test")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "initial")
	return dir
}
