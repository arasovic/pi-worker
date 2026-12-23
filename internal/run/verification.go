package run

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"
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

// defaultVerifyWaitDelay bounds how long output is still collected from
// processes a check left running, after it exits or its context ends.
const defaultVerifyWaitDelay = 5 * time.Second

// Verifier runs one command in a workspace directory and reports the
// process outcome.
type Verifier interface {
	Verify(ctx context.Context, dir string, argv []string) (Verification, error)
}

// defaultVerifier executes commands directly with os/exec, with no shell and
// no assembled command strings.
type defaultVerifier struct {
	waitDelay time.Duration // zero means defaultVerifyWaitDelay
}

// NewDefaultVerifier returns the os/exec-backed verifier.
func NewDefaultVerifier() Verifier {
	return &defaultVerifier{}
}

// Verify runs argv in dir, without a shell, and collects stdout and stderr in
// order. A command that cannot start is an error. So is a context that ends while
// it runs, wrapped so that the caller can tell an interrupted run from a failing
// check. A long failing output is shortened and written whole to a
// pi-worker-verify-*.log file, which is left to the OS to clean up.
func (v *defaultVerifier) Verify(ctx context.Context, dir string, argv []string) (Verification, error) {
	if len(argv) == 0 {
		return Verification{}, fmt.Errorf("verification command is empty")
	}
	var output verifyOutput
	defer output.discardLog()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Stdout = &output
	cmd.Stderr = &output
	cmd.WaitDelay = cmp.Or(v.waitDelay, defaultVerifyWaitDelay)
	err := cmd.Run()

	verification := Verification{Argv: argv}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return verification, fmt.Errorf("verification context: %w", ctxErr)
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
