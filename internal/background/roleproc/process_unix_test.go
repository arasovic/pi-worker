//go:build darwin || linux

package roleproc

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
)

// checkStarted requires the parent's side of a fresh child: the role token alone
// in argv, inherited environment, null standard streams and no child-side pipe
// end still open here.
func checkStarted(t *testing.T, p *Process, r Role, extraFiles int) {
	t.Helper()
	if got := p.cmd.Args[1:]; !slices.Equal(got, []string{string(r)}) {
		t.Errorf("args = %q, want the role token alone", got)
	}
	if p.cmd.Env != nil || p.cmd.Stdout != nil || p.cmd.Stderr != nil {
		t.Errorf("env, stdout, stderr = %v, %v, %v, want inherited and the null device", p.cmd.Env, p.cmd.Stdout, p.cmd.Stderr)
	}
	if len(p.cmd.ExtraFiles) != extraFiles {
		t.Fatalf("extra files = %d, want %d", len(p.cmd.ExtraFiles), extraFiles)
	}
	for i, f := range p.cmd.ExtraFiles {
		if _, err := f.Stat(); !errors.Is(err, os.ErrClosed) {
			t.Errorf("child end on fd %d is still open in the parent: %v", i+3, err)
		}
	}
}

func TestStartFailuresLeakNoFDs(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	_, _ = Start(missing, WorkerHost, nil) // lets the runtime open what it keeps
	before := bgtest.CountFDs()
	for _, tc := range []struct {
		name       string
		executable string
		role       Role
	}{
		{"empty executable", "", Supervisor},
		{"unknown role", testExecutable(t), Role("bogus")},
		{"missing executable, supervisor", missing, Supervisor},
		{"missing executable, worker host", missing, WorkerHost},
	} {
		if p, err := Start(tc.executable, tc.role, nil); p != nil || err == nil {
			t.Errorf("%s: Start = %v, %v, want an error", tc.name, p, err)
		}
	}
	if got := bgtest.CountFDs(); got != before {
		t.Fatalf("open fds = %d, want %d", got, before)
	}
}

func TestSupervisorChildExchangesFrames(t *testing.T) {
	p := startChild(t, Supervisor)
	checkStarted(t, p, Supervisor, 2)
	if sid, err := unix.Getsid(p.PID()); err != nil || sid != p.PID() {
		t.Errorf("session = %d, %v, want the supervisor's own %d", sid, err, p.PID())
	}

	// Payloads above the pipe buffer must not interleave.
	var wg sync.WaitGroup
	for i := range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := p.Send(bytes.Repeat([]byte{byte(i)}, 1<<20)); err != nil {
				t.Errorf("Send: %v", err)
				return
			}
			got, err := p.Receive()
			if err != nil || len(got) != 1<<20 || bytes.Count(got, got[:1]) != len(got) {
				t.Errorf("Receive = %d bytes, %v, want one whole payload", len(got), err)
			}
		}()
	}
	wg.Wait()

	if err := errors.Join(p.CloseRequest(), p.CloseRequest()); err != nil {
		t.Fatalf("CloseRequest twice: %v", err)
	}
	if _, err := p.Receive(); err != io.EOF {
		t.Fatalf("Receive after CloseRequest = %v, want io.EOF", err)
	}
	waits := make(chan error, 3)
	for range 3 {
		go func() { waits <- p.Wait() }()
	}
	for range 3 {
		if err := await(t, waits, "Wait"); err != nil {
			t.Errorf("Wait: %v", err)
		}
	}
	if err := p.Close(); err != nil {
		t.Errorf("Close after exit: %v", err)
	}
}

func TestWorkerHostChildExitsWhenOwnershipCloses(t *testing.T) {
	p := startChild(t, WorkerHost)
	checkStarted(t, p, WorkerHost, 3)
	// A worker host stays in its supervisor's session.
	if sid, err := unix.Getsid(p.PID()); err != nil || sid == p.PID() {
		t.Errorf("session = %d, %v, want the parent's", sid, err)
	}
	if err := errors.Join(p.CloseOwnership(), p.CloseOwnership()); err != nil {
		t.Fatalf("CloseOwnership twice: %v", err)
	}
	if _, err := p.Receive(); err != io.EOF {
		t.Fatalf("Receive = %v, want io.EOF", err)
	}
	// Exit 0 also proves the child's pipe ends were close-on-exec.
	if err := p.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
}

func TestChildExitCodeReachesEveryWait(t *testing.T) {
	p := startChild(t, Supervisor)
	if err := p.Send(exitFrame); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if _, err := p.Receive(); err != io.EOF {
		t.Fatalf("Receive = %v, want io.EOF", err)
	}
	for range 2 {
		var exit *exec.ExitError
		if err := p.Wait(); !errors.As(err, &exit) || exit.ExitCode() != exitCode {
			t.Fatalf("Wait = %v, want exit code %d", err, exitCode)
		}
	}
	if err := p.Close(); err != nil {
		t.Fatalf("Close of an exited child = %v, want nil", err)
	}
}
