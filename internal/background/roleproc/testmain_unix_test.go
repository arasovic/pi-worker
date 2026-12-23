//go:build darwin || linux

package roleproc

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
)

// roleProcessExitCanary makes an echoing child exit with code 95.
var roleProcessExitCanary = []byte("__role_process_test_exit__")

// A worker-host child with workerHostStuckEnv set ignores its pipes and lives
// until it is killed. It records its pid in workerHostStuckPIDFileEnv.
const (
	workerHostStuckEnv        = "PI_WORKER_ROLEPROC_TEST_STUCK"
	workerHostStuckPIDFileEnv = "PI_WORKER_ROLEPROC_TEST_STUCK_PIDFILE"
)

// TestMain plays the role child when the binary is started with a role token.
// A supervisor child echoes frames. A worker-host child waits for its owner to
// close the ownership pipe.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 {
		if r := Role(os.Args[1]); r == Supervisor || r == WorkerHost {
			os.Exit(runTestChild(r))
		}
	}
	os.Exit(m.Run())
}

func runTestChild(r Role) int {
	pipes, err := OpenChild(r)
	if err != nil {
		fmt.Fprintf(os.Stderr, "OpenChild: %v\n", err)
		return 91
	}
	defer pipes.Close()
	// An exec after this one must not inherit the transport ends.
	if err := bgtest.CheckCloexec(pipes.Request, pipes.Response, pipes.Ownership); err != nil {
		fmt.Fprintf(os.Stderr, "CheckCloexec: %v\n", err)
		return 96
	}
	if r == Supervisor {
		return echoFrames(pipes)
	}
	if os.Getenv(workerHostStuckEnv) != "" {
		_ = os.WriteFile(os.Getenv(workerHostStuckPIDFileEnv), fmt.Appendf(nil, "%d", os.Getpid()), 0o600)
		// A bare select {} would trip the runtime's deadlock detector.
		for {
			time.Sleep(24 * time.Hour)
		}
	}
	switch n, err := pipes.Ownership.Read(make([]byte, 1)); {
	case n == 0 && err == io.EOF:
		return 0
	case n > 0:
		return 97 // the ownership pipe carries no bytes
	default:
		return 98
	}
}

func echoFrames(pipes *Child) int {
	for {
		payload, err := ReadFrame(pipes.Request, FrameLimit)
		switch {
		case err == io.EOF:
			return 0
		case err != nil:
			fmt.Fprintf(os.Stderr, "ReadFrame: %v\n", err)
			return 92
		case bytes.Equal(payload, roleProcessExitCanary):
			return 95
		}
		if err := WriteFrame(pipes.Response, payload, FrameLimit); err != nil {
			fmt.Fprintf(os.Stderr, "WriteFrame: %v\n", err)
			return 93
		}
	}
}
