// Command release checks that the repository is ready for a release and builds
// the release archives.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/arasovic/pi-worker/internal/releaseartifact"
	"github.com/arasovic/pi-worker/internal/releasenotice"
)

// releaser is what a release does outside this process. A test replaces a part.
type releaser struct {
	runGo         func(ctx context.Context, args ...string) error
	gitOutput     func(*exec.Cmd) ([]byte, error)
	moduleCache   func(context.Context) (string, error)
	verifyNotices func(content []byte, moduleCache string) error
	build         func(context.Context, releaseartifact.Options) error
}

func newReleaser() releaser {
	return releaser{
		runGo: func(ctx context.Context, args ...string) error {
			return exec.CommandContext(ctx, "go", args...).Run()
		},
		gitOutput:     (*exec.Cmd).CombinedOutput,
		moduleCache:   releasenotice.ModuleCache,
		verifyNotices: releasenotice.Verify,
		build:         releaseartifact.Build,
	}
}

func main() {
	if err := newReleaser().release(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
}

func (r releaser) release(ctx context.Context, args []string) error {
	options, err := parseOptions(args)
	if err != nil {
		return err
	}
	root, err := releaseartifact.RepositoryRoot()
	if err != nil {
		return err
	}
	if err := r.ensureCleanWorktree(ctx, root); err != nil {
		return err
	}
	if err := r.ensureHead(ctx, root, options.Commit); err != nil {
		return err
	}
	if err := r.verifyModules(ctx, root); err != nil {
		return err
	}
	if err := r.checkNotices(ctx, root); err != nil {
		return err
	}
	return r.build(ctx, options)
}

// parseOptions reads the command line. Build validates the values.
func parseOptions(args []string) (releaseartifact.Options, error) {
	var none releaseartifact.Options
	flags := flag.NewFlagSet("release", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	version := flags.String("version", "", "release version")
	commit := flags.String("commit", "", "release commit")
	buildDate := flags.String("build-date", "", "release build date")
	output := flags.String("output", "dist", "output directory")
	if err := flags.Parse(args); err != nil {
		return none, err
	}
	if flags.NArg() != 0 {
		return none, errors.New("usage: release --version <value> --commit <value> --build-date <RFC3339> --output <directory>")
	}
	for _, required := range []struct{ name, value string }{
		{"--version", *version},
		{"--commit", *commit},
		{"--build-date", *buildDate},
		{"--output", *output},
	} {
		if required.value == "" {
			return none, fmt.Errorf("%s is required", required.name)
		}
	}
	date, err := time.Parse(time.RFC3339, *buildDate)
	if err != nil {
		return none, fmt.Errorf("--build-date: %w", err)
	}
	if date.Location() != time.UTC {
		return none, errors.New("--build-date must be UTC")
	}
	return releaseartifact.Options{Version: *version, Commit: *commit, BuildDate: date, OutputDir: *output}, nil
}

func (r releaser) verifyModules(ctx context.Context, root string) error {
	if err := r.runGo(ctx, "-C", root, "mod", "verify"); err != nil {
		return fmt.Errorf("verify Go modules: %w", err)
	}
	return nil
}

// checkNotices checks THIRD_PARTY_NOTICES of root against the module cache.
func (r releaser) checkNotices(ctx context.Context, root string) error {
	moduleCache, err := r.moduleCache(ctx)
	switch {
	case errors.Is(err, releasenotice.ErrEmptyModuleCache):
		return err
	case err != nil:
		return fmt.Errorf("query GOMODCACHE: %w", err)
	}
	notices, err := os.ReadFile(filepath.Join(root, "THIRD_PARTY_NOTICES"))
	if err != nil {
		return err
	}
	return r.verifyNotices(notices, moduleCache)
}
