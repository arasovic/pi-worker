//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background"
	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/runlog"
	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
)

// pidsPrintedBy runs a command that prints process ids. It may fail with no
// output when there are none.
func pidsPrintedBy(t *testing.T, name string, args ...string) []int {
	t.Helper()
	out, err := exec.Command(name, args...).Output()
	var exitErr *exec.ExitError
	if err != nil && (!errors.As(err, &exitErr) || len(out) != 0) {
		t.Fatalf("%s %v: %v", name, args, err)
	}
	var pids []int
	for _, field := range strings.Fields(string(out)) {
		pid, err := strconv.Atoi(field)
		if err != nil {
			t.Fatalf("%s %v printed %q", name, args, out)
		}
		pids = append(pids, pid)
	}
	return pids
}

// requireLockHolders fails unless exactly the processes want have the file at
// path open. It checks nothing on a machine without lsof.
func requireLockHolders(t *testing.T, path string, want ...int) {
	t.Helper()
	if _, err := exec.LookPath("lsof"); err != nil {
		return
	}
	if got := pidsPrintedBy(t, "lsof", "-t", "--", path); !slices.Equal(got, want) {
		t.Fatalf("%s held open by %v, want %v", path, got, want)
	}
}

// inFlightWorker starts a `run` whose worker holds its answer, and returns it
// once that worker is prompted.
func inFlightWorker(t *testing.T) (r *inFlightRun, manager *background.Manager, supervisorPID, piPID int) {
	t.Helper()
	cli := newTestCLI()
	newGitWorkspace(t)
	manager = cli.useFakePi(t, heldScript("never finished", time.Minute))
	pidFile := filepath.Join(t.TempDir(), "pi.pid")
	t.Setenv("FAKEPI_PIDFILE", pidFile)
	r = cli.startInFlight(context.Background(), []string{"run", "--json", "--model", "acme/m-1", "--task", "go"})
	runID := r.runID(t)
	waitForPrompt(t)
	snap, err := manager.Status(runID)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	return r, manager, snap.Supervisor.PID, readPIDFile(t, pidFile)
}

// killRunProcesses kills the supervisor with the worker host in its group, and
// Pi in its own. The supervisor is this process's child, so only the reaping of
// the command under test lets it go.
func killRunProcesses(t *testing.T, supervisorPID, piPID int) {
	t.Helper()
	members := pidsPrintedBy(t, "pgrep", "-g", strconv.Itoa(supervisorPID))
	if len(members) < 2 {
		t.Fatalf("supervisor group %d = %v, want the supervisor and its worker host", supervisorPID, members)
	}
	_ = syscall.Kill(-supervisorPID, syscall.SIGKILL)
	_ = syscall.Kill(-piPID, syscall.SIGKILL)
	for _, pid := range append(members, piPID) {
		if pid != supervisorPID {
			waitForProcessGone(t, "run process", pid)
		}
	}
}

// TestRunReportsAKilledSupervisorAtOnce requires exit 9 within seconds and no
// document. Without reaping, the killed child stays a zombie that looks alive
// and the wait never ends.
func TestRunReportsAKilledSupervisorAtOnce(t *testing.T) {
	r, _, supervisorPID, piPID := inFlightWorker(t)
	runID := r.runID(t)
	killRunProcesses(t, supervisorPID, piPID)

	select {
	case <-r.done:
	case <-time.After(10 * time.Second):
		// Unblock the command so that the test can end, then fail it.
		var status syscall.WaitStatus
		_, _ = syscall.Wait4(supervisorPID, &status, 0, nil)
		<-r.done
		t.Fatalf("run still waiting 10s after its supervisor was killed; stderr = %q", r.stderr.String())
	}
	code, stdout, stderr := r.finish(t, time.Second)
	if code != 9 || stdout != "" || !strings.Contains(stderr, "pi-worker: run "+runID+": supervisor is no longer there") {
		t.Fatalf("run = (%d, %q, %q), want exit 9, no document and the reason", code, stdout, stderr)
	}
	waitForProcessGone(t, "supervisor", supervisorPID)
}

func TestRunReportsAnUnreadableRunAsAFailure(t *testing.T) {
	r, manager, supervisorPID, piPID := inFlightWorker(t)
	runID := r.runID(t)
	t.Cleanup(func() { killRunProcesses(t, supervisorPID, piPID) })
	// The processes of the run still write into the directory. A deletion fails
	// when a new file appears in it, and a rename does not.
	if err := os.Rename(filepath.Dir(manager.DebugLogPath(runID)), filepath.Join(t.TempDir(), "gone")); err != nil {
		t.Fatalf("move stored state away: %v", err)
	}

	code, stdout, stderr := r.finish(t, 10*time.Second)
	if code != 9 || stdout != "" || !strings.Contains(stderr, "pi-worker: load snapshot ("+runID+"): ") {
		t.Fatalf("run = (%d, %q, %q), want exit 9, no document and the read failure", code, stdout, stderr)
	}
}

// setupSupervisedBinary prepares the built binary to run as a process of its
// own, with a home of its own and the fake Pi on PATH as `pi`.
func setupSupervisedBinary(t *testing.T, s *script.Script) (string, *background.Manager) {
	t.Helper()
	bin, err := workerBin()
	if err != nil {
		t.Fatal(err)
	}
	setFakePiScript(t, s)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	piDir := t.TempDir()
	if err := os.Symlink(fakePiBin, filepath.Join(piDir, "pi")); err != nil {
		t.Fatalf("link fake Pi: %v", err)
	}
	t.Setenv("PATH", piDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Chdir(t.TempDir())
	root, err := runlog.Dir()
	if err != nil {
		t.Fatalf("runlog.Dir: %v", err)
	}
	manager, err := background.NewManager(root, "", t.TempDir(), 1)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	return bin, manager
}

// TestRunGoesOnWithoutItsTerminal sends the waiting `run` what it gets when its
// terminal is closed.
func TestRunGoesOnWithoutItsTerminal(t *testing.T) {
	bin, manager := setupSupervisedBinary(t, heldScript("done", 2*time.Second))
	var stderr lockedBuffer
	cmd := exec.Command(bin, "run", "--model", "acme/m-1", "--task", "go")
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start run: %v", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	waitForPrompt(t)
	runID := runIDFromRunLine(t, stderr.String())
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGHUP); err != nil {
		t.Fatalf("hang up the waiting command: %v", err)
	}
	_ = cmd.Wait()

	snap, err := manager.Wait(context.Background(), runID, time.Minute)
	if err != nil || !snap.Terminal || snap.Outcome == nil || *snap.Outcome != contracts.OutcomeCompleted {
		t.Fatalf("Wait = (terminal %v, outcome %v, %v), want the run completed", snap.Terminal, snap.Outcome, err)
	}
}

// TestRunIsCancelledWhileStopped sends the waiting `run` what it gets from a
// "kill %1" after Ctrl-Z.
func TestRunIsCancelledWhileStopped(t *testing.T) {
	bin, _ := setupSupervisedBinary(t, heldScript("done", 2*time.Second))
	cmd := exec.Command(bin, "run", "--model", "acme/m-1", "--task", "go")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start run: %v", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	waitForPrompt(t)

	pid := cmd.Process.Pid
	stop := syscall.Kill(pid, syscall.SIGSTOP)
	_, wait := syscall.Wait4(pid, nil, syscall.WUNTRACED, nil)
	if err := errors.Join(stop, wait, syscall.Kill(pid, syscall.SIGTERM), syscall.Kill(pid, syscall.SIGCONT)); err != nil {
		t.Fatalf("terminate the stopped command: %v", err)
	}
	_ = cmd.Wait()

	if code := cmd.ProcessState.ExitCode(); code != exitCancelled {
		t.Errorf("exit %d, want %d", code, exitCancelled)
	}
}

// TestRunNeverReportsANormallyExitingSupervisorAsGone repeats the race between
// the reaping of an exiting supervisor and the read of its terminal state.
func TestRunNeverReportsANormallyExitingSupervisorAsGone(t *testing.T) {
	bin, _ := setupSupervisedBinary(t, happyScript("done"))
	const runs, lanes = 20, 4
	lane := make(chan struct{}, lanes)
	var wg sync.WaitGroup
	for range runs {
		lane <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-lane }()
			cmd := exec.Command(bin, "run", "--model", "acme/m-1", "--task", "go")
			var stdout, stderr strings.Builder
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := cmd.Run()
			if err != nil || strings.Contains(stderr.String(), "supervisor is no longer there") || !strings.Contains(stdout.String(), "outcome=completed") {
				t.Errorf("run: %v; stdout = %q; stderr = %q", err, stdout.String(), stderr.String())
			}
		}()
	}
	wg.Wait()
}

var acceptedLine = regexp.MustCompile(`^run (\S+) accepted with `)

// TestRunsCommandsOnADeadSupervisor kills only the supervisor of a background
// run and follows what every command then says about it, up to the warning of
// the next run. The owner lock is what proves the death: nothing reaps here.
func TestRunsCommandsOnADeadSupervisor(t *testing.T) {
	cli := newTestCLI()
	newGitWorkspace(t)
	manager := cli.useFakePi(t, heldScript("never finished", 2*time.Minute))
	records, _ := cli.env.recordsDir()
	legacy, _ := cli.env.legacyRoot()

	code, stdout, stderr := cli.run(t, []string{"run", "--background", "--json", "--model", "acme/m-1", "--task", "go", "--timeout", "5m"}, "")
	if code != 0 {
		t.Fatalf("run = (%d, %q, %q)", code, stdout, stderr)
	}
	runID, _ := decodeObject(t, stdout)["runId"].(string)
	var snap snapshot.Snapshot
	waitUntil(t, 30*time.Second, "a running worker", func() bool {
		var err error
		if snap, err = manager.Status(runID); err != nil {
			t.Fatalf("Status: %v", err)
		}
		return len(snap.Workers) == 1 && snap.Workers[0].Process != nil
	})
	supervisor, worker := snap.Supervisor.PID, snap.Workers[0].Process
	reap := func() {
		var status syscall.WaitStatus
		_, _ = syscall.Wait4(supervisor, &status, 0, nil)
	}
	t.Cleanup(func() { _ = syscall.Kill(supervisor, syscall.SIGKILL); reap() })

	runDir := filepath.Join(records, runID)
	lockPath := filepath.Join(runDir, runlog.OwnerLockName)
	requireExist(t, true, lockPath, filepath.Join(runDir, "record.jsonl"), filepath.Join(runDir, "snapshot.json"))
	requireExist(t, false, legacy)
	// No worker host inherits the lock.
	requireLockHolders(t, lockPath, supervisor)

	if err := syscall.Kill(supervisor, syscall.SIGKILL); err != nil {
		t.Fatalf("kill supervisor %d: %v", supervisor, err)
	}
	waitUntil(t, 10*time.Second, "a free owner lock", func() bool { return runlog.ProbeOwnerLock(runDir) == runlog.LockFree })

	gone := func(command string) string {
		return "pi-worker: runs " + command + " " + runID + ": supervisor is no longer there; the run was interrupted and will not finish\n"
	}
	code, stdout, stderr = cli.run(t, []string{"runs", "list", "--json"}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("runs list = (%d, %q, %q)", code, stdout, stderr)
	}
	requireContains(t, stdout, `"runId":"`+runID+`"`, `"outcome":"interrupted"`, `"path":"`+runDir+`"`)
	for _, command := range []string{"status", "wait"} {
		started := time.Now()
		code, stdout, stderr = cli.run(t, []string{"runs", command, runID, "--json"}, "")
		if code != 9 || stderr != gone(command) || decodeObject(t, stdout)["terminal"] != false || time.Since(started) > 5*time.Second {
			t.Fatalf("runs %s = (%d, %q, %q) after %v, want the last state at once and exit 9", command, code, stdout, stderr, time.Since(started))
		}
	}
	code, stdout, stderr = cli.run(t, []string{"runs", "cancel", runID}, "")
	if code != 9 || stdout != "" || stderr != "pi-worker: runs cancel "+runID+": supervisor is no longer there; the record cannot be finished from here\n" {
		t.Fatalf("runs cancel = (%d, %q, %q)", code, stdout, stderr)
	}
	waitUntil(t, 10*time.Second, "the orphaned worker gone", func() bool { return !processAlive(worker.PID, worker.CreateTime) })
	requireLockHolders(t, lockPath)

	setFakePiScript(t, happyScript("second run"))
	code, stdout, stderr = cli.run(t, []string{"run", "--background", "--model", "acme/m-1", "--task", "go"}, "")
	second := acceptedLine.FindStringSubmatch(stdout)
	if code != 0 || second == nil {
		t.Fatalf("second run = (%d, %q, %q)", code, stdout, stderr)
	}
	if _, err := manager.Wait(context.Background(), second[1], time.Minute); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	requireContains(t, stderr, "pi-worker: warning: an earlier run was interrupted: "+runDir+"\n")
}
