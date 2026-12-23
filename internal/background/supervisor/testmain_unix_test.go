//go:build darwin || linux

package supervisor

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/background/workerhost"
)

// roleProcessExitCanary is a test-only sentinel frame payload that instructs
// the spawned child role process to shut down immediately.
var roleProcessExitCanary = []byte("__role_process_test_exit__")

// supervisorHandoffTamperedWorkspace is the workspace value the opt-in
// bind-mismatch test child substitutes for the request's real workspace
// in its accepted reply snapshot: exactly one Snapshot-represented field
// that the starter's strict bind must report, while every other field of
// the reply stays bound to the request and to the exact child PID.
const supervisorHandoffTamperedWorkspace = "tampered-workspace"

// TestMain controls child role process testing lifecycle:
// when invoked with an internal role argument it enters that child
// mode; otherwise it delegates to the standard test runner.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case string(roleproc.Supervisor):
			// This mode comes first: Serve opens the role descriptors itself, and a second
			// wrapper over them would race its close. It does not return.
			if os.Getenv(supervisorDispatchSignalChildEnv) != "" {
				runSupervisorDispatchSignalChild()
			}
			pipes, err := roleproc.OpenChild(roleproc.Supervisor)
			if err != nil {
				fmt.Fprintf(os.Stderr, "roleproc.OpenChild: %v\n", err)
				os.Exit(91)
			}
			// The flag is set by roleproc.OpenChild after this exec,
			// not inherited through exec. Verify CLOEXEC on the
			// existing handles via F_GETFD.
			if err := bgtest.CheckCloexec(pipes.Request, pipes.Response, pipes.Ownership); err != nil {
				fmt.Fprintf(os.Stderr, "CheckCloexec: %v\n", err)
				os.Exit(96)
			}

			// The flow test's mode: after the real exchange the child takes its own
			// admission ticket and runs one real worker host.
			if outcomePath := os.Getenv(supervisorDriverOutcomeEnv); outcomePath != "" {
				runSupervisorWorkerDriver(pipes, outcomePath, os.Getenv(supervisorDriverHoldEnv))
			}

			// The handoff tests' mode runs the real start exchange. The value of
			// supervisorHandoffChildEnv is how long an accepted child stays alive.
			if hold := os.Getenv(supervisorHandoffChildEnv); hold != "" {
				result, err := receiveStart(pipes)
				if err != nil {
					fmt.Fprintf(os.Stderr, "receiveStart: %v\n", err)
					os.Exit(90)
				}
				if !result.accepted {
					// A complete rejection already answered the handshake
					// and rolled back every artifact; exit cleanly.
					os.Exit(88)
				}
				holdDuration, perr := time.ParseDuration(hold)
				if perr != nil {
					fmt.Fprintf(os.Stderr, "parse %s hold %q: %v\n", supervisorHandoffChildEnv, hold, perr)
					os.Exit(89)
				}
				// Accepted: behave like a supervisor that lives on after
				// the exchange instead of exiting immediately.
				time.Sleep(holdDuration)
				os.Exit(0)
			}
			// The starter-side bind-mismatch and partial-frame tests set
			// their own environment variables — each value is a Go
			// duration bounding how long the child keeps running after its
			// deliberately damaged reply — switching this child out of the
			// echo loop into one of the two damaged-reply modes below.
			// Each mode never returns. Unset or empty keeps the echo
			// behavior every earlier role-process test relies on.
			if hold := os.Getenv(supervisorHandoffBindMismatchChildEnv); hold != "" {
				runSupervisorHandoffBindMismatchChild(pipes, supervisorHandoffBindMismatchChildEnv, hold)
			}
			if hold := os.Getenv(supervisorHandoffPartialFrameChildEnv); hold != "" {
				runSupervisorHandoffPartialFrameChild(pipes, supervisorHandoffPartialFrameChildEnv, hold)
			}
			for {
				payload, err := roleproc.ReadFrame(pipes.Request, roleproc.FrameLimit)
				if err != nil {
					if err == io.EOF {
						pipes.Close()
						os.Exit(0)
					}
					fmt.Fprintf(os.Stderr, "roleproc.ReadFrame: %v\n", err)
					os.Exit(92)
				}
				if bytes.Equal(payload, roleProcessExitCanary) {
					pipes.Close()
					os.Exit(95)
				}
				if err := roleproc.WriteFrame(pipes.Response, payload, roleproc.FrameLimit); err != nil {
					fmt.Fprintf(os.Stderr, "roleproc.WriteFrame: %v\n", err)
					os.Exit(93)
				}
			}
		case string(roleproc.WorkerHost):
			os.Exit(workerhost.Serve(os.Stderr))
		}
	}
	code := m.Run()
	bgtest.RemoveBuilds()
	os.Exit(code)
}

// supervisorHandoffChildAcceptedSnapshot reads the request and prepares the run
// as receiveStart does, so that the damaged replies differ from a real one only
// in the intended damage.
func supervisorHandoffChildAcceptedSnapshot(pipes *roleproc.Child) (snapshot.Snapshot, error) {
	payload, err := roleproc.ReadFrame(pipes.Request, roleproc.FrameLimit)
	if err != nil {
		return snapshot.Snapshot{}, fmt.Errorf("read request frame: %w", err)
	}
	req, err := decodeRequest(payload)
	if err != nil {
		return snapshot.Snapshot{}, fmt.Errorf("decode request frame: %w", err)
	}
	prep, err := prepare(req)
	if err != nil {
		return snapshot.Snapshot{}, fmt.Errorf("prepare acceptance: %w", err)
	}
	return prep.snapshot, nil
}

// holdSupervisorHandoffChild keeps a test child alive for hold and exits 0, so
// that the starter has a live child to kill and an orphan still ends.
func holdSupervisorHandoffChild(envVar, hold string) {
	holdDuration, perr := time.ParseDuration(hold)
	if perr != nil {
		fmt.Fprintf(os.Stderr, "parse %s hold %q: %v\n", envVar, hold, perr)
		os.Exit(89)
	}
	time.Sleep(holdDuration)
	os.Exit(0)
}

// runSupervisorHandoffBindMismatchChild accepts the run, replies with a
// tampered workspace and holds. It does not return.
func runSupervisorHandoffBindMismatchChild(pipes *roleproc.Child, envVar, hold string) {
	snap, err := supervisorHandoffChildAcceptedSnapshot(pipes)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", envVar, err)
		os.Exit(80)
	}
	// Mismatch exactly one Snapshot-represented field. The durable
	// acceptance on disk is untouched: only the wire copy deviates.
	snap.Workspace = supervisorHandoffTamperedWorkspace
	payload, err := encodeAccepted(snap)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: encode accepted reply: %v\n", envVar, err)
		os.Exit(80)
	}
	if err := roleproc.WriteFrame(pipes.Response, payload, roleproc.FrameLimit); err != nil {
		fmt.Fprintf(os.Stderr, "%s: write accepted reply frame: %v\n", envVar, err)
		os.Exit(80)
	}
	pipes.Close()
	holdSupervisorHandoffChild(envVar, hold)
}

// runSupervisorHandoffPartialFrameChild accepts the run, sends a length prefix
// and half of the reply, closes the pipe and holds. It does not return.
func runSupervisorHandoffPartialFrameChild(pipes *roleproc.Child, envVar, hold string) {
	snap, err := supervisorHandoffChildAcceptedSnapshot(pipes)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", envVar, err)
		os.Exit(81)
	}
	payload, err := encodeAccepted(snap)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: encode accepted reply: %v\n", envVar, err)
		os.Exit(81)
	}
	// Announce the full reply length but write only the leading half of
	// the payload: the starter must observe a frame cut off mid-payload.
	partial := len(payload) / 2
	if partial <= 0 || partial >= len(payload) {
		fmt.Fprintf(os.Stderr, "%s: reply payload of %d bytes cannot be split in half\n", envVar, len(payload))
		os.Exit(81)
	}
	var prefix [4]byte
	binary.BigEndian.PutUint32(prefix[:], uint32(len(payload)))
	if _, err := pipes.Response.Write(prefix[:]); err != nil {
		fmt.Fprintf(os.Stderr, "%s: write frame length prefix: %v\n", envVar, err)
		os.Exit(81)
	}
	if _, err := pipes.Response.Write(payload[:partial]); err != nil {
		fmt.Fprintf(os.Stderr, "%s: write partial reply payload: %v\n", envVar, err)
		os.Exit(81)
	}
	// Closing the response writer sends EOF mid-payload.
	pipes.Close()
	holdSupervisorHandoffChild(envVar, hold)
}
