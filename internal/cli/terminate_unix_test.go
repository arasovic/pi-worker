//go:build darwin || linux

package cli

import (
	"os/signal"
	"syscall"
	"testing"
	"time"
)

// TestInterruptContextCancelsOnShutdownSignals requires SIGTERM, which harness
// timeouts send first, and SIGHUP, which a closed terminal sends, to cancel like
// Ctrl-C. A regression kills the test binary, which receives the signals here.
func TestInterruptContextCancelsOnShutdownSignals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		signal syscall.Signal
	}{
		{name: "SIGINT", signal: syscall.SIGINT},
		{name: "SIGTERM", signal: syscall.SIGTERM},
		{name: "SIGHUP", signal: syscall.SIGHUP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if signal.Ignored(tc.signal) {
				t.Skip("these tests were started with the signal ignored")
			}
			ctx, stop := interruptContext()
			defer stop()

			if err := syscall.Kill(syscall.Getpid(), tc.signal); err != nil {
				t.Fatalf("signal self with %v: %v", tc.signal, err)
			}
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
				t.Fatalf("command context not cancelled by %v", tc.signal)
			}
		})
	}
}
