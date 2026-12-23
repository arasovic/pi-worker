//go:build darwin || linux

package background

import (
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
	"github.com/arasovic/pi-worker/internal/background/roleproc"
)

// waitRoleProcessExit waits up to bound for the child to exit on its own and
// returns its exit code. The cleanup kill is the only kill, and only a failing
// test reaches it.
func waitRoleProcessExit(t *testing.T, wait func() error, bound time.Duration) int {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- wait() }()
	select {
	case err := <-done:
		if err == nil {
			return 0
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) || !exit.Exited() {
			t.Fatalf("Wait = %v, want a voluntary exit", err)
		}
		return exit.ExitCode()
	case <-time.After(bound):
		t.Fatalf("role child did not exit on its own within %s", bound)
		return 0
	}
}

// startRawHost starts a worker-host child over pipes the test holds itself,
// so it can put anything on the request pipe.
func startRawHost(t *testing.T) (cmd *exec.Cmd, request, ownership *os.File) {
	t.Helper()
	open := func() (*os.File, *os.File) {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatalf("create pipe: %v", err)
		}
		t.Cleanup(func() { r.Close(); w.Close() })
		return r, w
	}
	requestReader, requestWriter := open()
	responseReader, responseWriter := open()
	ownershipReader, ownershipWriter := open()
	_ = responseReader // held open and never read
	cmd = exec.Command(testExe(t), string(roleproc.WorkerHost))
	cmd.ExtraFiles = []*os.File{requestReader, responseWriter, ownershipReader}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start worker host: %v", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	requestReader.Close()
	responseWriter.Close()
	ownershipReader.Close()
	return cmd, requestWriter, ownershipWriter
}

// TestWorkerHostSpawnedChildBlockedTerminalWriteSelfExitsWithinGrace is
// the real-subprocess regression for the child transport cleanup
// contract: a spawned host runs through ExtraFiles ->
// openChildRolePipes -> receiveWorkerHost while the parent leaves the
// response reader open and unread, and the run's terminal result is
// larger than the pipe capacity (but far below the frame limit), so the
// terminal write blocks. The parent closes only ownership — never
// draining the response pipe, never killing — and the host must exit on
// its own within its child-side write grace, configured through the
// child's TestMain mode rather than the parent's package global. With
// blocking inherited descriptors whose deadlines are unsupported, the
// blocked write pinned the host until the parent's fallback kill.
func TestWorkerHostSpawnedChildBlockedTerminalWriteSelfExitsWithinGrace(t *testing.T) {
	t.Setenv(workerHostExecuteEnv, "1")
	// The child parses this in TestMain and shortens its own write
	// grace; the parent's package global stays untouched.
	t.Setenv(workerHostWriteGraceEnv, "1s")

	// Size the terminal explanation above the response pipe capacity.
	// On Linux the capacity of a default pipe is measured with
	// F_GETPIPE_SZ on a probe pipe (startRoleProcess pipes are equally
	// default pipes); elsewhere a fixed size far above the default
	// capacity is used.
	probeR, probeW, err := os.Pipe()
	if err != nil {
		t.Fatalf("create capacity probe pipe: %v", err)
	}
	capacity := workerHostPipeCapacityBytes(t, probeR)
	probeR.Close()
	probeW.Close()
	textSize := 256 << 10
	if capacity > 0 {
		textSize = 2*capacity + 8<<10
	}
	if textSize > roleproc.FrameLimit/4 {
		t.Fatalf("terminal payload size %d approaches the private frame limit", textSize)
	}
	big := strings.Repeat("x", textSize)

	pidPath := filepath.Join(t.TempDir(), "fakepi.pid")
	bgtest.UseFakePi(t, bgtest.HappyPath(big))
	t.Setenv("FAKEPI_PIDFILE", pidPath)

	p, err := roleproc.Start(testExe(t), roleproc.WorkerHost)
	if err != nil {
		t.Fatalf("startRoleProcess: %v", err)
	}
	t.Cleanup(func() { _ = p.Close() })

	req := validWorkerHostRequest()
	req.workspace = t.TempDir()
	req.piExecutable = bgtest.FakePi(t)
	payload, err := encodeWorkerHostRequest(req)
	if err != nil {
		t.Fatalf("encode worker host request: %v", err)
	}
	if err := p.Send(payload); err != nil {
		t.Fatalf("send request frame: %v", err)
	}
	if err := p.CloseRequest(); err != nil {
		t.Logf("CloseRequest: %v", err)
	}

	// Wait until the run completed and the host cleaned Pi up: the host
	// is then blocked writing the oversized terminal frame into the
	// unread response pipe.
	piPID := bgtest.ReadPIDFile(t, pidPath)
	bgtest.WaitProcessGone(t, piPID)

	// Close only ownership. The response reader stays open and unread,
	// and the host is never killed and never drained by the parent.
	if err := p.CloseOwnership(); err != nil {
		t.Fatalf("close ownership writer: %v", err)
	}

	// The host must exit on its own within its child-side write grace:
	// the pollable response descriptor's absolute write deadline fails
	// the blocked write and the host returns.
	code := waitRoleProcessExit(t, p.Wait, 20*time.Second)
	// Exit code 71 is the execute-mode child's own receiveWorkerHost
	// failure exit; a force-killed host would report a signal, never
	// this voluntary code.
	if code != 71 {
		t.Fatalf("host exit code = %d, want its own receiveWorkerHost failure exit 71 (not a kill)", code)
	}
}

// TestWorkerHostSpawnedChildPartialRequestOwnerLossSelfExits is the
// real-subprocess regression for the request read: a spawned host runs
// through ExtraFiles -> openChildRolePipes -> receiveWorkerHost, the
// parent sends a frame length prefix announcing a payload far larger
// than the bytes actually sent, and leaves the request writer open, so
// the host's request read can never complete on its own. Closing only
// ownership must cancel the exchange and expire the host's request-read
// deadline: the pending read returns, the host answers one terminal
// frame and exits on its own — and no Pi is ever launched. With a
// blocking inherited request descriptor, owner loss could not interrupt
// the partial read and pinned the host until a parent kill.
func TestWorkerHostSpawnedChildPartialRequestOwnerLossSelfExits(t *testing.T) {
	logPath := bgtest.UseFakePi(t, bgtest.HappyPath("never"))
	pidPath := filepath.Join(t.TempDir(), "fakepi.pid")
	t.Setenv("FAKEPI_PIDFILE", pidPath)
	t.Setenv(workerHostExecuteEnv, "1")

	cmd, request, ownership := startRawHost(t)

	// Announce a payload below the private frame limit but far beyond
	// the pipe capacity and the bytes sent: the request read stays
	// pending until owner loss expires it. The request writer stays
	// open — no EOF can ever end the read.
	const announced = 1 << 20 // 1 MiB, well below the 64 MiB frame limit
	partial := make([]byte, 4+4096)
	binary.BigEndian.PutUint32(partial[:4], announced)
	for i := 4; i < len(partial); i++ {
		partial[i] = 'p'
	}
	if _, err := request.Write(partial); err != nil {
		t.Fatalf("write partial request frame: %v", err)
	}

	// Close only ownership: the host must cancel the pending request
	// read and exit on its own.
	if err := ownership.Close(); err != nil {
		t.Fatalf("close ownership writer: %v", err)
	}

	if code := waitRoleProcessExit(t, cmd.Wait, 20*time.Second); code != 0 {
		t.Fatalf("host exit code = %d, want voluntary exit 0 after the cancelled partial request", code)
	}

	// No Pi was ever launched: no request log and no pid file exist.
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatalf("request log %s exists after a partial request: Pi must never launch", logPath)
	}
	if _, err := os.Stat(pidPath); !os.IsNotExist(err) {
		t.Fatalf("fakepi pid file %s exists after a partial request: Pi must never launch", pidPath)
	}
}
