//go:build darwin || linux

package supervisor

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/testutil/gitenv"
	"golang.org/x/sys/unix"
)

// modeEnv picks how the supervisor child behaves.
const modeEnv = "PI_WORKER_SUPERVISOR_TEST_MODE"

// acceptedHold keeps an accepted child running past the handoff. The others
// outlive the test that must kill them, and still end by themselves.
const (
	acceptedHold = 500 * time.Millisecond
	damagedHold  = 30 * time.Second
)

// TestMain runs this test binary as a supervisor child when it is started with
// the role argument.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == string(roleproc.Supervisor) {
		os.Exit(runChild(os.Getenv(modeEnv)))
	}
	gitenv.UnsetRepository()
	code := m.Run()
	bgtest.RemoveBuilds()
	os.Exit(code)
}

func runChild(mode string) int {
	switch mode {
	case "exit at once":
		return 7
	case "never answers": // does not even read the request
		time.Sleep(damagedHold)
		return 0
	case "signal during the exchange":
		// Serve opens the role pipes itself.
		server := newServer(os.Stderr)
		server.receive = func(*roleproc.Child) (startResult, error) {
			if err := unix.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
				os.Exit(84)
			}
			time.Sleep(200 * time.Millisecond)
			return startResult{}, nil
		}
		return server.serve()
	}
	pipes, err := roleproc.OpenChild(roleproc.Supervisor)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 90
	}
	if mode == "accept" {
		result, err := receiveStart(pipes)
		if err != nil || !result.accepted {
			return 88
		}
		time.Sleep(acceptedHold)
		return 0
	}
	if err := answerBadly(pipes, mode); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", mode, err)
		return 91
	}
	pipes.Close()
	time.Sleep(damagedHold)
	return 0
}

// answerBadly prepares the run as receiveStart does, so that the reply differs
// from a real one only in the intended damage.
func answerBadly(pipes *roleproc.Child, mode string) error {
	payload, err := roleproc.ReadFrame(pipes.Request)
	if err != nil {
		return err
	}
	req, err := decodeRequest(payload)
	if err != nil {
		return err
	}
	var reply []byte
	switch mode {
	case "long rejection":
		reply, err = encodeRejected(strings.Repeat("r", 4*maxRejectionReason))
	default:
		var prep *preparation
		if prep, err = prepare(req); err != nil {
			return err
		}
		if mode == "other workspace" {
			prep.snapshot.Workspace = "tampered"
		}
		reply, err = encodeAccepted(prep.snapshot)
	}
	if err != nil {
		return err
	}
	switch mode {
	case "malformed reply":
		reply = []byte("{}")
	case "partial reply":
		// The frame announces the whole reply and stops halfway.
		_, err = pipes.Response.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(reply))), reply[:len(reply)/2]...))
		return err
	}
	return roleproc.WriteFrame(pipes.Response, reply)
}
