package supervisor

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/background/snapshot"
)

// Serve runs one supervisor role child over the pipes it inherited and returns
// its exit code. It writes only failures to stderr.
func Serve(stderr io.Writer) int {
	return newServer(stderr).serve()
}

// server is one supervisor role child.
type server struct {
	stderr   io.Writer
	receive  func(*roleproc.Child) (startResult, error)
	identify identifyFunc
}

// identifyFunc reads the identity of a live process.
type identifyFunc func(pid int) (snapshot.ProcessIdentity, error)

func newServer(stderr io.Writer) *server {
	return &server{stderr: stderr, receive: receiveStart, identify: snapshot.IdentifyProcess}
}

func (s *server) serve() int {
	pipes, err := roleproc.OpenChild(roleproc.Supervisor)
	if err != nil {
		fmt.Fprintf(s.stderr, "pi-worker: open %s role pipes: %v\n", roleproc.Supervisor, err)
		return roleproc.ExitPipesUnavailable
	}
	// Installed before the handshake, so a SIGTERM during it does not kill the
	// child, and kept until the terminal snapshot is written, so a second one
	// does not either. An accepted run then ends as cancelled.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result, err := s.receive(pipes)
	if err != nil {
		fmt.Fprintf(s.stderr, "pi-worker: receive %s: %v\n", roleproc.Supervisor, err)
	}
	if !result.accepted {
		if err := result.preparation.rollback(); err != nil {
			fmt.Fprintf(s.stderr, "pi-worker: roll back %s preparation: %v\n", roleproc.Supervisor, err)
		}
		return roleproc.ExitExchangeFailed
	}
	// Held until the terminal snapshot and the last line of the record are
	// written.
	defer result.preparation.releaseOwnerLock()
	executable, err := os.Executable()
	if err != nil {
		fmt.Fprintf(s.stderr, "pi-worker: resolve own executable for %s: %v\n", roleproc.Supervisor, err)
		return roleproc.ExitExecutableUnavailable
	}
	if err := s.runAccepted(ctx, executable, result); err != nil {
		fmt.Fprintf(s.stderr, "pi-worker: run accepted %s run: %v\n", roleproc.Supervisor, err)
		return roleproc.ExitRunFailed
	}
	return roleproc.ExitSucceeded
}
