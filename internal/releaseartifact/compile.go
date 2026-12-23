package releaseartifact

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// compile builds the binary of target from the repository at root.
func (b builder) compile(ctx context.Context, root string, target platform, options Options, binary string) error {
	ldflags := strings.Join([]string{
		"-s",
		"-w",
		"-X", "github.com/arasovic/pi-worker/internal/buildinfo.Version=" + options.Version,
		"-X", "github.com/arasovic/pi-worker/internal/buildinfo.Commit=" + options.Commit,
		"-X", "github.com/arasovic/pi-worker/internal/buildinfo.BuildDate=" + options.BuildDate.Format(time.RFC3339),
	}, " ")
	cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-buildvcs=false", "-o", binary, "-ldflags", ldflags, packagePath)
	cmd.Dir = root
	cmd.Env = buildEnvironment(os.Environ(), target)
	if err := b.run(cmd); err != nil {
		return fmt.Errorf("build %s/%s: %w", target.GOOS, target.GOARCH, err)
	}
	return nil
}

// runCombined runs cmd and puts its output into the error.
func runCombined(cmd *exec.Cmd) error {
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, bytes.TrimSpace(output))
	}
	return nil
}

// buildEnvironment is host with every setting that can change the bytes of a
// build replaced by a fixed one.
func buildEnvironment(host []string, target platform) []string {
	fixed := []string{
		"GOPROXY=off",
		"GOSUMDB=off",
		"GOTOOLCHAIN=local",
		"GOWORK=off",
		"GOFLAGS=-mod=readonly",
		"GOENV=off",
		"GOTELEMETRY=off",
		"GOEXPERIMENT=none",
		"GOFIPS140=off",
		"GOAMD64=v1",
		"GOARM64=v8.0",
		"GOOS=" + target.GOOS,
		"GOARCH=" + target.GOARCH,
		"CGO_ENABLED=0",
	}
	replaced := func(entry string) bool {
		return slices.ContainsFunc(fixed, func(setting string) bool {
			key, _, _ := strings.Cut(setting, "=")
			return strings.HasPrefix(entry, key+"=")
		})
	}
	return append(slices.DeleteFunc(slices.Clone(host), replaced), fixed...)
}
