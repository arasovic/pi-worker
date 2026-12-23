package piversion

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"time"
)

const (
	// maxOutputBytes bounds what is read from the probed program.
	maxOutputBytes = 4096
	// waitDelay bounds the wait for a child of it that keeps the pipes open.
	waitDelay = 100 * time.Millisecond
)

// Probe runs executable with --version and returns its trimmed standard output.
func Probe(ctx context.Context, executable string) (string, error) {
	cmd := exec.CommandContext(ctx, executable, "--version")
	cmd.WaitDelay = waitDelay
	output := &boundedBuffer{limit: maxOutputBytes}
	cmd.Stdout = output
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return "", err
	}
	if output.exceeded {
		return "", errors.New("version output exceeds limit")
	}
	return strings.TrimSpace(output.buffer.String()), nil
}

// boundedBuffer keeps the first limit bytes and records that more came.
type boundedBuffer struct {
	buffer   bytes.Buffer // a field, so that ReadFrom cannot pass the limit
	limit    int
	exceeded bool
}

func (b *boundedBuffer) Write(data []byte) (int, error) {
	kept := data[:min(len(data), b.limit-b.buffer.Len())]
	b.exceeded = b.exceeded || len(kept) < len(data)
	b.buffer.Write(kept)
	return len(data), nil
}
