//go:build darwin || linux

package cli

import (
	"bytes"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// TestInterruptHelper is the subprocess of the test below: it runs Main on an
// open stdin that never delivers the prompt.
func TestInterruptHelper(t *testing.T) {
	if os.Getenv(interruptHelperEnv) != "1" {
		return
	}
	os.Exit(Main([]string{"run", "--model", "acme/m-1"}, os.Stdin, os.Stdout, os.Stderr))
}

// TestFirstInterruptWhileReadingStdinPromptExitsPromptly requires death by
// SIGINT while the prompt is read: interception installed before that read
// would swallow the first Ctrl-C and hang.
func TestFirstInterruptWhileReadingStdinPromptExitsPromptly(t *testing.T) {
	if os.Getenv(interruptHelperEnv) == "1" {
		return // the helper test owns this environment
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestInterruptHelper$")
	// Nothing of the developer's environment reaches the helper.
	cmd.Env = []string{interruptHelperEnv + "=1"}
	var childOutput bytes.Buffer
	cmd.Stdout = &childOutput
	cmd.Stderr = &childOutput
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("create stdin pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	defer stdin.Close()

	time.Sleep(300 * time.Millisecond)
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("signal helper: %v", err)
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatalf("helper exited successfully; want death by SIGINT")
		}
		status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
		if !ok {
			t.Fatalf("no wait status: %v", cmd.ProcessState)
		}
		if !status.Signaled() || status.Signal() != syscall.SIGINT {
			t.Fatalf("helper exit = %v, want death by SIGINT (default interrupt behavior); output: %s", cmd.ProcessState, childOutput.String())
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("pi-worker hung after the first interrupt while reading the stdin prompt")
	}
}
