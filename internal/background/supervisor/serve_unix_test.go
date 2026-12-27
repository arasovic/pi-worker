//go:build darwin || linux

package supervisor

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
	"golang.org/x/sys/unix"
)

// runDeadline bounds the wait for a supervisor to answer or to reach a state.
const runDeadline = 90 * time.Second

// shippedRun is one task accepted by the shipped binary, with nothing injected.
type shippedRun struct {
	req      Request
	accepted *snapshot.Snapshot
	store    *snapshot.Store
}

func startShipped(t *testing.T, sc *script.Script, data ...run.DataFile) shippedRun {
	t.Helper()
	bgtest.UseFakePi(t, sc)
	acceptedAt := time.Now().UTC().Truncate(time.Second)
	req := minimalStartRequest()
	req.AcceptedAt, req.RunID = acceptedAt, acceptedAt.Format("20060102T150405Z")+"-1"
	req.Tasks = []run.Task{{Prompt: "run the task", Model: "acme/m-1", Data: data}}
	req.Workspace, req.BackgroundRoot, req.AdmissionRoot = t.TempDir(), t.TempDir(), t.TempDir()
	req.MaxModelWorkers, req.PiExecutable = 1, bgtest.FakePi(t)
	ctx, cancel := context.WithTimeout(context.Background(), runDeadline)
	defer cancel()
	accepted, err := Start(ctx, bgtest.PiWorker(t), nil, req)
	if accepted == nil || err != nil {
		t.Fatalf("Start = %v, %v, want an accepted run", accepted, err)
	}
	t.Cleanup(func() { killChild(accepted.Supervisor.PID) })
	store, err := snapshot.NewStore(req.BackgroundRoot)
	if err != nil {
		t.Fatal(err)
	}
	return shippedRun{req: req, accepted: accepted, store: store}
}

// waitFor polls the stored snapshot, the only view a parent has of the run.
func (r shippedRun) waitFor(t *testing.T, reached func(snapshot.Snapshot) bool) snapshot.Snapshot {
	t.Helper()
	deadline := time.Now().Add(runDeadline)
	for {
		snap, err := r.store.Load(r.req.RunID)
		if err != nil {
			t.Fatal(err)
		}
		if reached(snap) {
			return snap
		}
		if time.Now().After(deadline) {
			t.Fatalf("run stayed at %q with workers %+v", snap.State, snap.Workers)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func isTerminal(s snapshot.Snapshot) bool { return s.Terminal }

func TestSupervisorFinishesAnAcceptedRun(t *testing.T) {
	// Every "<" takes 6 bytes in the request of the worker, which is then above
	// the limit that the request of the run passed.
	large := run.DataFile{Path: "large.xml", Content: bytes.Repeat([]byte("<"), RequestLimit/5)}
	r := startShipped(t, bgtest.HappyPath("end-to-end answer"), large)
	snap := r.waitFor(t, isTerminal)
	worker := snap.Workers[0]
	if snap.State != snapshot.RunCompleted || worker.State != snapshot.WorkerCompleted || worker.Result == nil ||
		worker.Result.Status != pi.StatusCompleted || worker.Result.Explanation != "end-to-end answer" {
		t.Fatalf("snapshot = %+v, want a completed run with the answer", snap)
	}
	if worker.Process == nil || worker.Process.PID == snap.Supervisor.PID {
		t.Errorf("worker process = %+v, want its own", worker.Process)
	}
	requireCleanExit(t, snap.Supervisor.PID)
	requireNoTickets(t, r.req.AdmissionRoot)
}

// A signalled supervisor ends its run as cancelled. A killed one cannot, and its
// worker host still cleans up Pi when the ownership pipe closes.
func TestSupervisorStops(t *testing.T) {
	for _, tc := range []struct {
		name    string
		script  *script.Script
		spawn   string // how the fake Pi starts its descendant
		signals []unix.Signal
		killed  bool
	}{
		{"SIGTERM with a descendant holding stdout", bgtest.InFlight("late"), "FAKEPI_SPAWN_DETACH_STDOUT_PIDFILE",
			[]unix.Signal{unix.SIGTERM}, false},
		{"two SIGTERMs", bgtest.InFlight("late"), "FAKEPI_SPAWN_PIDFILE", []unix.Signal{unix.SIGTERM, unix.SIGTERM}, false},
		{"SIGKILL", bgtest.StuckPath(), "FAKEPI_SPAWN_PIDFILE", []unix.Signal{unix.SIGKILL}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			piFile, childFile := filepath.Join(t.TempDir(), "pi.pid"), filepath.Join(t.TempDir(), "descendant.pid")
			t.Setenv("FAKEPI_PIDFILE", piFile)
			t.Setenv(tc.spawn, childFile)
			r := startShipped(t, tc.script)
			supervisor := r.accepted.Supervisor.PID
			r.waitFor(t, func(s snapshot.Snapshot) bool { return s.State == snapshot.RunRunning })
			pids := []int{bgtest.ReadPIDFile(t, piFile), bgtest.ReadPIDFile(t, childFile)}
			t.Cleanup(func() {
				for _, pid := range pids {
					_ = unix.Kill(pid, unix.SIGKILL)
				}
			})
			for i, sig := range tc.signals {
				if i > 0 {
					time.Sleep(100 * time.Millisecond)
				}
				// The supervisor may be done before a second signal.
				if err := unix.Kill(supervisor, sig); err != nil && (i == 0 || !errors.Is(err, unix.ESRCH)) {
					t.Fatalf("signal %v: %v", sig, err)
				}
			}
			for _, pid := range pids {
				bgtest.WaitProcessGone(t, pid)
			}

			if tc.killed {
				if status := waitExit(t, supervisor); status.Signal() != unix.SIGKILL {
					t.Errorf("supervisor status = %v, want SIGKILL", status)
				}
				// Nothing finished the run, and the gate has the dead
				// owner's lease to reap.
				if snap := r.waitFor(t, func(snapshot.Snapshot) bool { return true }); snap.Terminal {
					t.Errorf("snapshot = %+v, want it left unfinished", snap)
				}
				st := bgtest.ReadAdmissionState(t, r.req.AdmissionRoot)
				if len(st.Tickets) != 1 || st.Tickets[0].State != "leased" || st.Tickets[0].OwnerPID != supervisor {
					t.Errorf("tickets = %+v, want the lease of supervisor %d", st.Tickets, supervisor)
				}
				return
			}
			snap := r.waitFor(t, isTerminal)
			if snap.State != snapshot.RunCancelled || snap.Workers[0].State != snapshot.WorkerCancelled || snap.Workers[0].FinishedAt == nil {
				t.Errorf("snapshot = %+v, want a cancelled run", snap)
			}
			requireCleanExit(t, supervisor)
			requireNoTickets(t, r.req.AdmissionRoot)
		})
	}
}

// A test binary cannot check this, because it holds descriptors of its own
// where the role pipes would be.
func TestSupervisorWithoutRolePipes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), startTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bgtest.PiWorker(t), string(roleproc.Supervisor))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != roleproc.ExitPipesUnavailable {
		t.Fatalf("exit = %v, want code %d; stderr:\n%s", err, roleproc.ExitPipesUnavailable, stderr.String())
	}
	if !strings.Contains(stderr.String(), string(roleproc.Supervisor)) {
		t.Errorf("stderr = %q, want the role named", stderr.String())
	}
}

// The signal handler is installed before the handshake, so the child ends by
// itself with its own exit code.
func TestServeSurvivesASignalDuringTheExchange(t *testing.T) {
	t.Setenv(modeEnv, "signal during the exchange")
	p, err := roleproc.Start(testExe(t), roleproc.Supervisor, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	var exit *exec.ExitError
	if err := p.Wait(); !errors.As(err, &exit) || exit.ExitCode() != roleproc.ExitExchangeFailed {
		t.Fatalf("Wait = %v, want exit code %d", err, roleproc.ExitExchangeFailed)
	}
}
