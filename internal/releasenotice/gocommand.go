package releasenotice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// goCommand runs the go command in dir. An empty dir is the working directory.
type goCommand func(ctx context.Context, dir string, args ...string) (goRun, error)

// goRun is the output of one run of the go command.
type goRun struct {
	stdout string
	stderr string
}

func runGo(ctx context.Context, dir string, args ...string) (goRun, error) {
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return goRun{stdout: stdout.String(), stderr: stderr.String()}, err
}

// ErrEmptyModuleCache reports that the go command named no module cache.
var ErrEmptyModuleCache = errors.New("GOMODCACHE is empty")

// ModuleCache returns the directory that holds the module sources.
func ModuleCache(ctx context.Context) (string, error) {
	run, err := runGo(ctx, "", "env", "GOMODCACHE")
	if err != nil {
		return "", err
	}
	cache := strings.TrimSpace(run.stdout)
	if cache == "" {
		return "", ErrEmptyModuleCache
	}
	return cache, nil
}

// goComplaint returns the line of stderr that explains a failure. A cold module
// cache reports its downloads before that line.
func goComplaint(stderr string) string {
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "go: downloading ") {
			continue
		}
		return line
	}
	return "the go command failed without an explanation"
}

// moduleRoot returns the directory of the go.mod that governs the working
// directory. The notices describe the build list of that module.
func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("determine the working directory: %w", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("find the module the notices describe: no go.mod above %q", dir)
		}
		dir = parent
	}
}
