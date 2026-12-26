package run

import (
	"context"
	"errors"
	"os/exec"
	"time"

	"github.com/arasovic/pi-worker/internal/pi"
)

// Verification is the outcome of the check command. Output, Truncated and LogFile
// are set only when it failed.
type Verification struct {
	Argv      []string `json:"argv"`
	ExitCode  int      `json:"exitCode"`
	Output    string   `json:"output,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
	LogFile   string   `json:"logFile,omitempty"`
}

// checkWaitDelay bounds how long output is still collected from processes that a
// check left running.
const checkWaitDelay = 5 * time.Second

func runCheck(ctx context.Context, dir string, argv []string) (Verification, error) {
	return runCheckWithDelay(ctx, dir, argv, checkWaitDelay)
}

// runCheckWithDelay runs argv in dir, without a shell, and collects stdout and
// stderr in order. A command that cannot start is an error. When ctx ends before
// the command does, the error is that of ctx, which tells an interrupted run from
// a failing check. A long failing output is shortened and written whole to a
// pi-worker-verify-*.log file, which is left to the OS to clean up.
func runCheckWithDelay(ctx context.Context, dir string, argv []string, waitDelay time.Duration) (Verification, error) {
	var output verifyOutput
	defer output.discardLog()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Stdout = &output
	cmd.Stderr = &output
	cmd.Cancel = func() error { return pi.EndTree(cmd.Process) }
	cmd.WaitDelay = waitDelay
	err := cmd.Run()

	verification := Verification{Argv: argv}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return verification, ctxErr
	}
	// ErrWaitDelay means the check exited 0 but left a process holding the output
	// pipe. The answer of a check is its own exit code, so it passed.
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		return verification, nil
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return verification, err
	}
	verification.ExitCode = exitErr.ExitCode()
	verification.Output = output.String()
	verification.Truncated = output.long()
	verification.LogFile = output.keepLog()
	return verification, nil
}
