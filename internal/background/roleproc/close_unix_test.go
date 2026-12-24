//go:build darwin || linux

package roleproc

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// waitHeld waits until another goroutine holds mu, which shows that a blocking
// Send or Receive has been entered.
func waitHeld(t *testing.T, mu *sync.Mutex) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for mu.TryLock() {
		mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("the blocking call was never entered")
		}
		time.Sleep(time.Millisecond)
	}
}

// killAtCleanup ends a child that the test keeps Close from killing.
func killAtCleanup(t *testing.T, p *Process) {
	t.Helper()
	pid := p.PID()
	t.Cleanup(func() {
		_ = unix.Kill(pid, unix.SIGKILL)
		_ = p.Wait()
	})
}

// Close must return while a Send and a Receive hold their mutexes, whether or
// not the kill works.
func TestCloseUnblocksSendAndReceive(t *testing.T) {
	for _, tc := range []struct {
		name    string
		killErr error
	}{
		{"kill succeeds", nil},
		{"kill fails", errors.New("forced kill failure")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(stuckEnv, "1")
			p := startChild(t, WorkerHost)
			if tc.killErr != nil {
				p.KillSignal = func() error { return tc.killErr }
				killAtCleanup(t, p)
			}
			sent, received, closed := make(chan error, 1), make(chan error, 1), make(chan error, 1)
			go func() { sent <- p.Send(make([]byte, 1<<20)) }()
			go func() {
				_, err := p.Receive()
				received <- err
			}()
			waitHeld(t, &p.sendMu)
			waitHeld(t, &p.receiveMu)

			go func() { closed <- p.Close() }()
			if err := await(t, closed, "Close"); !errors.Is(err, tc.killErr) {
				t.Fatalf("Close = %v, want %v", err, tc.killErr)
			}
			if await(t, sent, "Send") == nil || await(t, received, "Receive") == nil {
				t.Fatal("a blocked call returned no error")
			}
			if err := p.Send(nil); !errors.Is(err, errRequestClosed) {
				t.Fatalf("Send after Close = %v, want %v", err, errRequestClosed)
			}
		})
	}
}

// Close reports a failed kill to every caller and never retries it. A later
// Kill can still end the child.
func TestFailedKillIsCachedByCloseAndRetriedByKill(t *testing.T) {
	t.Setenv(stuckEnv, "1")
	p := startChild(t, WorkerHost)
	killErr := errors.New("forced kill failure")
	var fail atomic.Bool
	var kills atomic.Int32
	fail.Store(true)
	p.KillSignal = func() error {
		kills.Add(1)
		if fail.Load() {
			return killErr
		}
		return p.cmd.Process.Kill()
	}
	killAtCleanup(t, p)

	results := make(chan error, 4)
	for range cap(results) {
		go func() { results <- p.Close() }()
	}
	first := await(t, results, "Close")
	if !errors.Is(first, killErr) {
		t.Fatalf("Close = %v, want %v", first, killErr)
	}
	for range cap(results) - 1 {
		if err := await(t, results, "Close"); err != first {
			t.Fatalf("concurrent Close = %v, want the first error %v", err, first)
		}
	}

	fail.Store(false)
	if err := p.Kill(); err != nil || p.cmd.ProcessState == nil {
		t.Fatalf("Kill = %v, state %v, want a reaped child", err, p.cmd.ProcessState)
	}
	if err := p.Close(); err != first {
		t.Fatalf("Close after Kill = %v, want the first error %v", err, first)
	}
	if got := kills.Load(); got != 2 {
		t.Fatalf("kills = %d, want one from Close and one from Kill", got)
	}
}
