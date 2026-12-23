//go:build darwin || linux

package roleproc

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
)

// startStuck starts a child that stays alive without its pipes, and ends it at
// cleanup even after a Detach released the handle.
func startStuck(t *testing.T, r Role) (*Process, int) {
	t.Helper()
	t.Setenv(stuckEnv, "1")
	p := startChild(t, r)
	pid := p.PID()
	t.Cleanup(func() {
		_ = unix.Kill(pid, unix.SIGKILL)
		_, _ = unix.Wait4(pid, nil, 0, nil)
	})
	return p, pid
}

// checkReleased requires a detached child: the handle released without a wait,
// and the process still running.
func checkReleased(t *testing.T, p *Process, pid int) {
	t.Helper()
	if p.PID() != -1 || p.cmd.ProcessState != nil {
		t.Errorf("pid = %d, state = %v, want a released handle and no wait", p.PID(), p.cmd.ProcessState)
	}
	if !bgtest.ProcessAlive(pid) {
		t.Fatal("the detached child is gone")
	}
}

func TestDetachLeavesTheSupervisorRunning(t *testing.T) {
	p, pid := startStuck(t, Supervisor)
	// A repeated Detach and a deferred Close must not signal the child.
	for _, call := range []func() error{p.Detach, p.Detach, p.Close} {
		if err := call(); err != nil {
			t.Fatalf("Detach or Close: %v", err)
		}
		checkReleased(t, p, pid)
	}
	for _, f := range []*os.File{p.requests.file, p.responses.file} {
		if _, err := f.Stat(); !errors.Is(err, os.ErrClosed) {
			t.Errorf("parent pipe end is still open: %v", err)
		}
	}
	if err := p.Send(nil); !errors.Is(err, errRequestClosed) {
		t.Errorf("Send after Detach = %v, want %v", err, errRequestClosed)
	}
}

func TestDetachReportsAFailedCloseAndStillReleases(t *testing.T) {
	p, pid := startStuck(t, Supervisor)
	if err := p.requests.file.Close(); err != nil {
		t.Fatalf("close the request writer: %v", err)
	}

	first := p.Detach()
	if first == nil || !strings.Contains(first.Error(), "role process detach: close role process request writer") {
		t.Fatalf("Detach = %v, want the request writer's close failure", first)
	}
	if _, err := p.responses.file.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Errorf("response reader is still open: %v", err)
	}
	checkReleased(t, p, pid)
	for _, call := range []func() error{p.Detach, p.Close} {
		if err := call(); err != first {
			t.Errorf("repeated call = %v, want the first error", err)
		}
		checkReleased(t, p, pid)
	}
}

func TestWorkerHostCannotDetach(t *testing.T) {
	p, pid := startStuck(t, WorkerHost)
	want := fmt.Sprintf("only %q may detach, process role is %q", Supervisor, WorkerHost)
	if err := p.Detach(); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("Detach = %v, want %q", err, want)
	}
	// Nothing changed: the pipes work and Close still kills and reaps.
	if err := p.Send(nil); err != nil || p.PID() != pid {
		t.Fatalf("after the refusal: Send = %v, pid = %d, want nil and %d", err, p.PID(), pid)
	}
	if err := p.Close(); err != nil || p.cmd.ProcessState == nil {
		t.Fatalf("Close = %v, state %v, want a reaped child", err, p.cmd.ProcessState)
	}
}
