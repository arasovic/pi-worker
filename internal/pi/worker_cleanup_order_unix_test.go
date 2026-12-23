//go:build darwin || linux

package pi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
)

// gatedStdout lets a test see which side is closed first. Its Close closes the
// child's stdout, then lets the root write, and waits until the root is gone.
type gatedStdout struct {
	io.ReadCloser
	proc *piProcess
	gate string
}

func (w *gatedStdout) Close() error {
	if err := w.ReadCloser.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		return err
	}
	if err := os.WriteFile(w.gate, nil, 0o600); err != nil {
		return err
	}
	deadline := time.Now().Add(10 * time.Second)
	for w.proc.Running() {
		if time.Now().After(deadline) {
			return fmt.Errorf("root still running after the gate opened")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

// The fake root starts one descendant, answers the prompt, waits for the gate and
// writes again. A write to a closed stdout would kill it and leave the
// descendant behind.
func TestSessionCloseEndsTheProcessBeforeTheClient(t *testing.T) {
	dir := t.TempDir()
	pidFile, gate := filepath.Join(dir, "descendant.pid"), filepath.Join(dir, "gate")
	setupFakePiEnv(t, &script.Script{Triggers: map[string][]script.Step{
		requestPrompt: {reply(""), {WaitFile: gate}, {Raw: "ready"}},
	}})
	t.Setenv("FAKEPI_SPAWN_PIDFILE", pidFile)
	proc, err := newWorkerProcess(fakePiBin, t.TempDir())
	if err != nil {
		t.Fatalf("new process: %v", err)
	}
	proc.closeGrace = 250 * time.Millisecond
	t.Cleanup(func() { _ = proc.Close() })
	if err := proc.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	root := proc.Pid()
	descendant := readPIDFile(t, pidFile)
	killLeftover(t, descendant)
	client := newRPCClient(proc.stdin, &gatedStdout{ReadCloser: proc.stdout, proc: proc, gate: gate}, nil, nil)
	if err := newFrameWriter(proc.stdin).WriteFrame(request{Type: requestPrompt, Message: "go"}); err != nil {
		t.Fatalf("write prompt: %v", err)
	}

	(&session{proc: proc, client: client}).close()

	var exit *exec.ExitError
	if err := proc.Wait(); !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Errorf("root wait = %v, want killed by Close", err)
	}
	waitProcessGone(t, root)
	waitProcessGone(t, descendant)
}
