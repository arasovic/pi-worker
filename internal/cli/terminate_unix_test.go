//go:build darwin || linux

package cli

import (
	"syscall"
	"testing"
	"time"
)

// TestInterruptContextCancelsOnShutdownSignals requires SIGTERM, which
// harness timeouts send first, to cancel like Ctrl-C. A regression kills the
// test binary, which receives both signals here.
func TestInterruptContextCancelsOnShutdownSignals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		signal syscall.Signal
	}{
		{name: "SIGINT", signal: syscall.SIGINT},
		{name: "SIGTERM", signal: syscall.SIGTERM},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
