//go:build !darwin && !linux

package workerhost

import (
	"context"
	"fmt"
	"io"

	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/pi"
)

// workerHostPlatformSupported is false wherever role processes cannot
// start: Adapter.Run answers such platforms with the existing
// roleproc.ErrUnsupported result before any request validation (see
// worker_host_unix.go for the supported-platform twin).
const workerHostPlatformSupported = false

// execute returns the existing unsupported role-process result without
// launching a process or creating any pipe on unsupported platforms:
// the child host handler cannot run where role processes cannot start,
// and no host is spawned for it. Adapter.Run already answers
// unsupported platforms before request validation, so this method is
// reached only if Run's tail is called directly; it exists so Run
// compiles on every platform.
func (a *Adapter) execute(_ context.Context, req pi.WorkerRequest, _ []byte) pi.WorkerResult {
	return pi.WorkerResult{Model: req.Model, Status: pi.StatusUnavailable, Error: fmt.Sprintf("start worker host: %v", roleproc.ErrUnsupported)}
}

// Serve answers the worker-host role where no role process can run.
func Serve(stderr io.Writer) int {
	fmt.Fprintf(stderr, "pi-worker: %s role: %v\n", roleproc.WorkerHost, roleproc.ErrUnsupported)
	return roleproc.ExitUnsupportedPlatform
}
