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

// A supervisor child that reads exitFrame exits with exitCode and no answer.
var exitFrame = []byte("exit")

const exitCode = 95

// A child with stuckEnv set ignores its pipes, so only a signal ends it early.
// Its own exit bounds the orphan a killed test binary would leave behind.
const stuckEnv = "PI_WORKER_ROLEPROC_TEST_STUCK"

// TestMain plays the role child when the binary is started with a role token.
// A supervisor child echoes frames. A worker-host child waits for its owner to
// close the ownership pipe.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && Role(os.Args[1]).valid() {
		os.Exit(runTestChild(Role(os.Args[1])))
	}
	os.Exit(m.Run())
}

func runTestChild(r Role) int {
	if os.Getenv(stuckEnv) != "" {
		time.Sleep(2 * time.Minute)
		return 0
	}
	child, err := OpenChild(r)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 91
	}
	defer child.Close()
	// An exec after this one must not inherit the transport ends.
	if err := bgtest.CheckCloexec(child.Request, child.Response, child.Ownership); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 96
	}
	if r == WorkerHost {
		if n, err := child.Ownership.Read(make([]byte, 1)); n != 0 || err != io.EOF {
			return 98
		}
		return 0
	}
	for {
		payload, err := ReadFrame(child.Request, FrameLimit)
		switch {
		case err == io.EOF:
			return 0
		case err != nil:
			return 92
		case bytes.Equal(payload, exitFrame):
			return exitCode
		}
		if err := WriteFrame(child.Response, payload, FrameLimit); err != nil {
			return 93
		}
	}
}

func testExecutable(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	return exe
}

// startChild runs this test binary in role r and closes it at cleanup.
func startChild(t *testing.T, r Role) *Process {
	t.Helper()
	p, err := Start(testExecutable(t), r)
	if err != nil {
		t.Fatalf("Start(%q): %v", r, err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func await(t *testing.T, ch <-chan error, what string) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not return", what)
		return nil
	}
}
