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

const (
	// modeEnv picks how the worker-host child behaves.
	modeEnv = "PI_WORKER_WORKERHOST_TEST_MODE"
	// hostPIDEnv is where the stuck and deaf children record their pid.
	hostPIDEnv = "PI_WORKER_WORKERHOST_TEST_PIDFILE"
)

// TestMain runs this test binary as a worker-host child when it is started with
// the role argument.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == string(roleproc.WorkerHost) {
		os.Exit(runChild(os.Getenv(modeEnv)))
	}
	code := m.Run()
	bgtest.RemoveBuilds()
	os.Exit(code)
}

func runChild(mode string) int {
	if mode == "serve" {
		return Serve(os.Stderr)
	}
	pipes, err := roleproc.OpenChild(roleproc.WorkerHost)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 90
	}
	readRequest := func() { _, _ = roleproc.ReadFrame(pipes.Request, roleproc.FrameLimit) }
	switch mode {
	case "serve with a short write grace":
		server := newServer(pipes)
		server.writeGrace = time.Second
		if _, err := server.serve(); err != nil {
			return roleproc.ExitExchangeFailed
		}
		return 0
	case "crash":
		return 3
	case "exit without a result":
		_, _ = io.Copy(io.Discard, pipes.Request)
		return 0
	case "bad frame, then a result":
		readRequest()
		result, err := encodeResult(pi.WorkerResult{Status: pi.StatusCompleted})
		if err != nil {
			return 91
		}
		for _, frame := range [][]byte{[]byte(`{"schemaVersion":1,"kind":"unknown"}`), result} {
			if err := roleproc.WriteFrame(pipes.Response, frame, roleproc.FrameLimit); err != nil {
				return 92
			}
		}
		return 0
	case "stuck": // takes the request and ignores everything after it
		_, _ = io.Copy(io.Discard, pipes.Request)
	case "deaf": // never reads
	case "closes its response and stays":
		_ = pipes.Response.Close()
	default:
		return 93
	}
	if path := os.Getenv(hostPIDEnv); path != "" {
		_ = os.WriteFile(path, fmt.Appendf(nil, "%d", os.Getpid()), 0o600)
	}
	// Bounded, so that an orphan of a killed test binary ends by itself.
	time.Sleep(2 * time.Minute)
	return 0
}
