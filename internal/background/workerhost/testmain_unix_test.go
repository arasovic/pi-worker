//go:build darwin || linux

package workerhost

import (
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/pi"
)

// TestMain runs this test binary as a worker-host child when it is started with
// the role argument. The environment picks how the child behaves. With none of
// these variables set it waits for the ownership EOF and exits.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == string(roleproc.WorkerHost) {
		runChild()
	}
	code := m.Run()
	bgtest.RemoveBuilds()
	os.Exit(code)
}

const (
	// workerHostExecuteEnv runs the production handler.
	serveEnv = "PI_WORKER_BACKGROUND_TEST_WORKER_HOST_EXECUTE"
	// workerHostWriteGraceEnv shortens that handler's response write grace.
	writeGraceEnv = "PI_WORKER_BACKGROUND_TEST_WORKER_HOST_WRITE_GRACE"
	// workerHostStuckEnv ignores every pipe and lives forever.
	stuckEnv = "PI_WORKER_BACKGROUND_TEST_WORKER_HOST_STUCK"
	// workerHostClosedResponseEnv closes the response pipe, then does the same.
	closedResponseEnv = "PI_WORKER_BACKGROUND_TEST_WORKER_HOST_CLOSED_RESPONSE"
	// workerHostStuckPIDFileEnv is where the two modes above record their pid.
	stuckPIDFileEnv = "PI_WORKER_BACKGROUND_TEST_WORKER_HOST_STUCK_PIDFILE"
	// workerHostCrashEnv exits with code 3 without reading anything.
	crashEnv = "PI_WORKER_BACKGROUND_TEST_WORKER_HOST_CRASH"
	// workerHostProtocolFailureEnv answers with a malformed frame and then a
	// valid completed result.
	protocolFailureEnv = "PI_WORKER_BACKGROUND_TEST_WORKER_HOST_PROTOCOL_FAILURE"
)

// runChild never returns.
func runChild() {
	pipes, err := roleproc.OpenChild(roleproc.WorkerHost)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open role pipes: %v\n", err)
		os.Exit(roleproc.ExitPipesUnavailable)
	}
	switch {
	case os.Getenv(stuckEnv) != "":
		liveForever()
	case os.Getenv(closedResponseEnv) != "":
		_ = pipes.Response.Close()
		liveForever()
	case os.Getenv(crashEnv) != "":
		pipes.Close()
		os.Exit(3)
	case os.Getenv(serveEnv) != "":
		serveChild(pipes)
	case os.Getenv(protocolFailureEnv) != "":
		runProtocolFailureChild(pipes)
	}
	waitForOwnerEOF(pipes)
}

func liveForever() {
	if pidPath := os.Getenv(stuckPIDFileEnv); pidPath != "" {
		_ = os.WriteFile(pidPath, []byte(fmt.Sprintf("%d", os.Getpid())), 0o600)
	}
	// An empty select would trip the runtime deadlock detector.
	for {
		time.Sleep(24 * time.Hour)
	}
}

func serveChild(pipes *roleproc.Child) {
	// The child changes its own copy, never the parent test process's.
	if grace := os.Getenv(writeGraceEnv); grace != "" {
		d, err := time.ParseDuration(grace)
		if err != nil || d <= 0 {
			fmt.Fprintf(os.Stderr, "parse %s %q: %v\n", writeGraceEnv, grace, err)
			os.Exit(85)
		}
		workerHostWriteGrace = d
	}
	if _, err := receiveWorkerHost(pipes); err != nil {
		fmt.Fprintf(os.Stderr, "receiveWorkerHost: %v\n", err)
		os.Exit(roleproc.ExitExchangeFailed)
	}
	os.Exit(0)
}

// waitForOwnerEOF never reads the request pipe.
func waitForOwnerEOF(pipes *roleproc.Child) {
	n, err := pipes.Ownership.Read(make([]byte, 1))
	pipes.Close()
	switch {
	case n == 0 && err == io.EOF:
		os.Exit(0)
	case n > 0:
		os.Exit(97)
	default:
		os.Exit(98)
	}
}

// runProtocolFailureChild reads one request, writes a frame of an unknown kind
// and then a valid completed result, and exits 0.
func runProtocolFailureChild(pipes *roleproc.Child) {
	fail := func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, "protocol failure child: "+format+"\n", args...)
		os.Exit(86)
	}
	if _, err := roleproc.ReadFrame(pipes.Request, roleproc.FrameLimit); err != nil {
		fail("read request frame: %v", err)
	}
	terminal, err := encodeResult(pi.WorkerResult{
		Status:      pi.StatusCompleted,
		Explanation: "completed result sent after the malformed frame",
	})
	if err != nil {
		fail("encode terminal result: %v", err)
	}
	malformed := []byte("{\"schemaVersion\":1,\"kind\":\"not-a-real-kind\"}")
	for _, frame := range [][]byte{malformed, terminal} {
		if err := roleproc.WriteFrame(pipes.Response, frame, roleproc.FrameLimit); err != nil {
			fail("write frame: %v", err)
		}
	}
	pipes.Close()
	os.Exit(0)
}

// testExe returns the running test binary, which TestMain turns into a child.
func testExe(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	return exe
}
