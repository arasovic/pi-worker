//go:build darwin || linux

package supervisor

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
	"github.com/arasovic/pi-worker/internal/background/roleproc"
)

// supervisorDispatchSignalChildEnv makes a role child run Serve with a receive
// step that sends itself SIGTERM and rejects. TestMain reads it.
const supervisorDispatchSignalChildEnv = "PI_WORKER_BACKGROUND_TEST_SUPERVISOR_DISPATCH_SIGNAL"

// TestDispatchSupervisorRoleWithoutRolePipes runs the shipped binary with the
// supervisor token and no pipes. It must exit with ExitPipesUnavailable. A test
// binary cannot check this, because it holds descriptors of its own at fd 3
// and 4.
func TestDispatchSupervisorRoleWithoutRolePipes(t *testing.T) {
	var stderr strings.Builder
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bgtest.PiWorker(t), string(roleproc.Supervisor))
	cmd.Stderr = &stderr
	err := cmd.Run()

	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("child error = %v, want a failure exit status; stderr:\n%s", err, stderr.String())
	}
	if got := exitErr.ExitCode(); got != roleproc.ExitPipesUnavailable {
		t.Fatalf("child exit code = %d, want %d (roleproc.ExitPipesUnavailable); stderr:\n%s",
			got, roleproc.ExitPipesUnavailable, stderr.String())
	}
	if text := stderr.String(); strings.Contains(text, "is not dispatched yet") {
		t.Fatalf("child still refuses the supervisor token; stderr:\n%s", text)
	}
	if text := stderr.String(); !strings.Contains(text, string(roleproc.Supervisor)) {
		t.Fatalf("child reported no %s diagnostic; stderr:\n%s", roleproc.Supervisor, text)
	}
}

// TestDispatchSupervisorRoleSurvivesSignalDuringExchange requires that SIGTERM
// during the handshake does not kill the child: it must still exit with its own
// rejection code.
func TestDispatchSupervisorRoleSurvivesSignalDuringExchange(t *testing.T) {
	t.Setenv(supervisorDispatchSignalChildEnv, "1")
	p, err := roleproc.Start(testExe(t), roleproc.Supervisor)
	if err != nil {
		t.Fatalf("roleproc.Start: %v", err)
	}
	t.Cleanup(func() { _ = p.Close() })

	waitErr := p.Wait()
	var exitErr *exec.ExitError
	if !errors.As(waitErr, &exitErr) {
		t.Fatalf("child Wait = %v, want *exec.ExitError(%d)", waitErr, roleproc.ExitExchangeFailed)
	}
	if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		t.Fatalf("child died by signal %v during the exchange, want a voluntary exit; the interception must be installed before receiveStart", status.Signal())
	}
	if got := exitErr.ExitCode(); got != roleproc.ExitExchangeFailed {
		t.Fatalf("child exit code = %d, want %d (roleproc.ExitExchangeFailed)", got, roleproc.ExitExchangeFailed)
	}
}
