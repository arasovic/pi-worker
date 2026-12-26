//go:build darwin || linux

package pi

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
)

// processAlive reports whether a process with pid runs.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return (err == nil || err == syscall.EPERM) && !isZombie(pid)
}

// waitProcessGone allows for the short time that a killed process needs to end
// and to be collected.
func waitProcessGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for processAlive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d survived cleanup", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// killLeftover keeps a failed test from leaking a held descendant.
func killLeftover(t *testing.T, pid int) {
	t.Cleanup(func() {
		if processAlive(pid) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
}

// startWithDescendant starts a worker process whose fake pi launches one
// descendant, chosen by spawnVar, and returns the descendant's pid.
func startWithDescendant(t *testing.T, ctx context.Context, spawnVar string) (*piProcess, int) {
	t.Helper()
	pidFile := filepath.Join(t.TempDir(), "descendant.pid")
	t.Setenv(spawnVar, pidFile)
	proc, err := newWorkerProcess(fakePiBin, t.TempDir())
	if err != nil {
		t.Fatalf("new process: %v", err)
	}
	if err := proc.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	pid := readPIDFile(t, pidFile)
	killLeftover(t, pid)
	if !processAlive(pid) {
		t.Fatalf("descendant %d is not alive after start", pid)
	}
	return proc, pid
}

// Pi's bash tool starts commands in their own group, so every way of ending pi
// has to reach both an inherited and a detached descendant.
func TestProcessTeardownKillsDescendants(t *testing.T) {
	const inherited, detached = "FAKEPI_SPAWN_PIDFILE", "FAKEPI_SPAWN_DETACH_PIDFILE"
	tests := []struct {
		name, spawn string
		cancel      bool // end the context instead of calling Close
		hold        bool // pi ignores the end of stdin
		killed      bool
	}{
		{name: "cancellation", spawn: inherited, cancel: true, killed: true},
		{name: "cancellation, detached", spawn: detached, cancel: true, killed: true},
		{name: "forced close", spawn: inherited, hold: true, killed: true},
		{name: "clean exit", spawn: inherited},
		{name: "clean exit, detached", spawn: detached},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tt.hold {
				t.Setenv("FAKEPI_HOLD", "1")
			}
			proc, child := startWithDescendant(t, ctx, tt.spawn)
			if tt.hold {
				proc.closeGrace = 50 * time.Millisecond
			}
			parent := proc.Pid()
			if tt.spawn == detached {
				parentGroup, _ := syscall.Getpgid(parent)
				childGroup, _ := syscall.Getpgid(child)
				parentSession, _ := unix.Getsid(parent)
				childSession, _ := unix.Getsid(child)
				if parentGroup == childGroup || parentSession == childSession {
					t.Fatalf("fixture did not detach: group %d/%d, session %d/%d", parentGroup, childGroup, parentSession, childSession)
				}
			}

			if tt.cancel {
				cancel()
			} else if err := proc.Close(); err != nil {
				t.Fatalf("close: %v", err)
			}
			if err := proc.Wait(); (err != nil) != tt.killed {
				t.Errorf("Wait = %v, want killed %v", err, tt.killed)
			}
			waitProcessGone(t, parent)
			waitProcessGone(t, child)
			if err := proc.Close(); err != nil {
				t.Fatalf("close: %v", err)
			}
			if _, err := os.Stat(proc.sessionDir); !os.IsNotExist(err) {
				t.Errorf("session directory left behind: %v", err)
			}
		})
	}
}

// Pi saves its session after stdin ends, so a process that takes a moment to
// exit must not be killed.
func TestProcessCloseLetsPiExitByItself(t *testing.T) {
	slowExit := filepath.Join(t.TempDir(), "slow-exit")
	if err := os.WriteFile(slowExit, []byte("#!/bin/sh\ncat >/dev/null\nsleep 0.5\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	temporary, err := newWorkerProcess(slowExit, t.TempDir())
	if err != nil {
		t.Fatalf("new process: %v", err)
	}
	for name, proc := range map[string]*piProcess{
		"temporary session": temporary,
		"kept transcript":   newTranscriptProcess(slowExit, t.TempDir(), newTranscriptDir(t)),
	} {
		if err := proc.Start(context.Background()); err != nil {
			t.Fatalf("%s: start: %v", name, err)
		}
		if err := proc.Close(); err != nil {
			t.Fatalf("%s: close: %v", name, err)
		}
		if err := proc.Wait(); err != nil {
			t.Errorf("%s: Close killed the child: %v", name, err)
		}
	}
}

// After the reap the child's pid may name another process, whose descendants
// must not be listed or killed.
func TestProcessLeavesThePIDOfAReapedChildAlone(t *testing.T) {
	proc := startScriptedPi(t, &script.Script{})
	proc.tree.inspect = func(ProcessIdentity) []ProcessIdentity {
		t.Error("looked for descendants of a reaped child")
		return nil
	}
	_ = proc.stdin.Close()
	if err := proc.Wait(); err != nil {
		t.Fatalf("wait: %v", err)
	}
	proc.killTree()
	if err := proc.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

// cmd.Stderr stays nil. A writer there adds a pipe, and a descendant that
// keeps it open would block Wait for as long as it lives.
func TestProcessCloseDoesNotWaitForAStderrHolder(t *testing.T) {
	proc, _ := startWithDescendant(t, context.Background(), "FAKEPI_SPAWN_DETACH_STDERR_PIDFILE")
	closed := make(chan error, 1)
	go func() { closed <- proc.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close is blocked by the descendant holding stderr")
	}
	if err := proc.Wait(); err != nil {
		t.Errorf("Wait = %v, want a clean exit", err)
	}
}

// A descendant holding pi's stdout keeps EOF away from a pending read.
func TestProcessCloseReleasesAReadOfAHeldStdout(t *testing.T) {
	proc, child := startWithDescendant(t, context.Background(), "FAKEPI_SPAWN_DETACH_STDOUT_PIDFILE")
	read := make(chan error, 1)
	go func() {
		_, err := proc.stdout.Read(make([]byte, 1))
		read <- err
	}()
	if err := proc.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case <-read:
	case <-time.After(5 * time.Second):
		t.Fatal("stdout read still blocked after Close")
	}
	waitProcessGone(t, child)
}

func TestWorkerTimeoutLeavesNothingBehind(t *testing.T) {
	dir := t.TempDir()
	meta := filepath.Join(dir, "meta.json")
	t.Setenv("FAKEPI_META", meta)
	var pidFiles []string
	for _, name := range []string{"FAKEPI_PIDFILE", "FAKEPI_SPAWN_PIDFILE", "FAKEPI_SPAWN_DETACH_PIDFILE"} {
		pidFiles = append(pidFiles, filepath.Join(dir, name))
		t.Setenv(name, pidFiles[len(pidFiles)-1])
	}
	// Long enough for the handshake. The prompt never settles.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result, _ := runScripted(t, ctx, New(fakePiBin), modelScript(reply("")), WorkerRequest{})

	const want = "timed out: context deadline exceeded"
	if result.Status != StatusTimedOut || result.Error != want {
		t.Errorf("result = (%q, %q), want timed out %q", result.Status, result.Error, want)
	}
	for _, path := range pidFiles {
		pid := readPIDFile(t, path)
		killLeftover(t, pid)
		waitProcessGone(t, pid)
	}
	if _, err := os.Stat(sessionDirFromMeta(t, meta)); !os.IsNotExist(err) {
		t.Errorf("session directory left behind: %v", err)
	}
}
