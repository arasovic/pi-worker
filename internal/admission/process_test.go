//go:build darwin || linux

package admission

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const (
	helperRootEnv = "PI_WORKER_ADMISSION_TEST_ROOT"
	helperRunEnv  = "PI_WORKER_ADMISSION_TEST_RUN_ID"
)

// TestHelperSubprocess is one process of TestProcessesShareOneQueue. It waits
// for the only slot, says "leased" and releases when its stdin closes.
func TestHelperSubprocess(t *testing.T) {
	root := os.Getenv(helperRootEnv)
	if root == "" {
		return
	}
	exit := func(err error) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	g, err := Open(root, 1)
	if err != nil {
		exit(err)
	}
	tickets, err := g.Prepare([]Request{{RunID: os.Getenv(helperRunEnv), WorkerID: 1}})
	if err != nil {
		exit(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	lease, err := tickets[0].Wait(ctx)
	if err != nil {
		exit(err)
	}
	fmt.Println("leased")
	_, _ = io.Copy(io.Discard, os.Stdin)
	if err := lease.Release(); err != nil {
		exit(err)
	}
	os.Exit(0)
}

type helperProcess struct {
	cmd    *exec.Cmd
	stdin  io.Closer
	said   chan string // the first line of stdout
	stderr bytes.Buffer
}

func startHelper(t *testing.T, root, runID string) *helperProcess {
	t.Helper()
	p := &helperProcess{said: make(chan string, 1)}
	p.cmd = exec.Command(os.Args[0], "-test.run=^TestHelperSubprocess$", "-test.timeout=30s")
	p.cmd.Env = append(os.Environ(), helperRootEnv+"="+root, helperRunEnv+"="+runID)
	p.cmd.Stderr = &p.stderr
	stdin, err := p.cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	p.stdin = stdin
	stdout, err := p.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		p.said <- strings.TrimSpace(line)
	}()
	t.Cleanup(p.kill)
	return p
}

// kill ends the process without a release. It does nothing to an ended one.
func (p *helperProcess) kill() {
	_ = p.cmd.Process.Kill()
	_ = p.cmd.Wait()
}

func (p *helperProcess) mustLease(t *testing.T) {
	t.Helper()
	select {
	case line := <-p.said:
		if line != "leased" {
			p.kill()
			t.Fatalf("helper said %q, want leased; stderr: %s", line, &p.stderr)
		}
	case <-time.After(10 * time.Second):
		p.kill()
		t.Fatalf("helper got no lease; stderr: %s", &p.stderr)
	}
}

func (p *helperProcess) release(t *testing.T) {
	t.Helper()
	if err := p.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err := p.cmd.Wait(); err != nil {
		t.Fatalf("helper: %v; stderr: %s", err, &p.stderr)
	}
}

// waitForRuns polls until the state holds these runs, oldest first.
func waitForRuns(t *testing.T, root, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var runs []string
		for _, ticket := range readState(t, root).Tickets {
			runs = append(runs, ticket.RunID+":"+ticket.State)
		}
		got := strings.Join(runs, " ")
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("runs = %q, want %q", got, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Real processes prove the lock between processes, and the identity of an owner
// against the real process table.
func TestProcessesShareOneQueue(t *testing.T) {
	root := t.TempDir()
	first := startHelper(t, root, "a")
	first.mustLease(t)
	queuedThenKilled := startHelper(t, root, "b")
	waitForRuns(t, root, "a:leased b:queued")
	leasedThenKilled := startHelper(t, root, "c")
	waitForRuns(t, root, "a:leased b:queued c:queued")
	last := startHelper(t, root, "d")
	waitForRuns(t, root, "a:leased b:queued c:queued d:queued")

	queuedThenKilled.kill()
	first.release(t)
	leasedThenKilled.mustLease(t) // before d, which queued later
	waitForRuns(t, root, "c:leased d:queued")
	leasedThenKilled.kill()
	last.mustLease(t)
	last.release(t)
	waitForRuns(t, root, "")
}
