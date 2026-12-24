// Package releaseartifact builds the release archives of pi-worker, one tar.gz
// per target and a file with their checksums. The same source and options give
// the same bytes.
package releaseartifact

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/arasovic/pi-worker/internal/piversion"
)

// platform is one target of a release.
type platform struct {
	GOOS   string
	GOARCH string
}

// targets is the build matrix of a release.
var targets = []platform{
	{GOOS: "darwin", GOARCH: "arm64"},
	{GOOS: "darwin", GOARCH: "amd64"},
	{GOOS: "linux", GOARCH: "arm64"},
	{GOOS: "linux", GOARCH: "amd64"},
}

const (
	licenseFile = "LICENSE"
	noticeFile  = "THIRD_PARTY_NOTICES"
	packagePath = "./cmd/pi-worker"
)

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Options configure one release build.
type Options struct {
	Version   string    // a semantic version with a leading "v"
	Commit    string    // a full commit hash
	BuildDate time.Time // in UTC
	OutputDir string    // must not exist yet
}

// builder is what a build does outside this process. A test replaces a part.
type builder struct {
	run          func(*exec.Cmd) error
	createOutput func(path string) (io.WriteCloser, error)
	openSource   func(path string) (sourceFile, error)
}

func newBuilder() builder {
	return builder{
		run:          runCombined,
		createOutput: func(path string) (io.WriteCloser, error) { return os.Create(path) },
		openSource:   func(path string) (sourceFile, error) { return os.Open(path) },
	}
}

// Build cross-builds every target and writes the archives and checksums.txt into
// options.OutputDir. The directory appears only when all of them are complete.
func Build(ctx context.Context, options Options) error {
	return newBuilder().build(ctx, options)
}

func (b builder) build(ctx context.Context, options Options) (err error) {
	if err := validateOptions(options); err != nil {
		return err
	}
	root, err := RepositoryRoot()
	if err != nil {
		return err
	}
	// Staged beside the output, so that one rename publishes it.
	staging, err := os.MkdirTemp(filepath.Dir(options.OutputDir), "."+filepath.Base(options.OutputDir)+".staging-")
	if err != nil {
		return fmt.Errorf("create staging directory: %w", err)
	}
	published := false
	defer func() {
		if published {
			return
		}
		if removeErr := os.RemoveAll(staging); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("remove staging directory: %w", removeErr))
		}
	}()

	var archives []string
	for _, target := range targets {
		name := archiveName(options.Version, target)
		if err := b.buildArchive(ctx, root, target, options, filepath.Join(staging, name)); err != nil {
			return err
		}
		archives = append(archives, name)
	}
	if err := writeChecksums(staging, archives); err != nil {
		return err
	}
	if err := os.Chmod(staging, 0o755); err != nil {
		return fmt.Errorf("set output directory permissions: %w", err)
	}
	if err := os.Rename(staging, options.OutputDir); err != nil {
		return fmt.Errorf("publish output directory: %w", err)
	}
	published = true
	return nil
}

// buildArchive compiles one target in a directory of its own and archives it.
func (b builder) buildArchive(ctx context.Context, root string, target platform, options Options, archive string) (err error) {
	work, err := os.MkdirTemp("", "pi-worker-release-")
	if err != nil {
		return fmt.Errorf("create temporary build directory: %w", err)
	}
	defer func() {
		if removeErr := os.RemoveAll(work); removeErr != nil && err == nil {
			err = fmt.Errorf("remove temporary build directory: %w", removeErr)
		}
	}()
	binary := filepath.Join(work, "pi-worker")
	if err := b.compile(ctx, root, target, options, binary); err != nil {
		return err
	}
	return b.createArchive(binary, filepath.Join(root, licenseFile), filepath.Join(root, noticeFile), archive, options.BuildDate)
}

func validateOptions(options Options) error {
	version, tagged := strings.CutPrefix(options.Version, "v")
	if !tagged || !piversion.ValidSemanticVersion(version) {
		return fmt.Errorf("invalid version %q", options.Version)
	}
	if !commitPattern.MatchString(options.Commit) {
		return fmt.Errorf("invalid commit %q", options.Commit)
	}
	if options.BuildDate.Location() != time.UTC {
		return errors.New("build date must be UTC")
	}
	if options.OutputDir == "" {
		return errors.New("output directory is required")
	}
	info, err := os.Lstat(options.OutputDir)
	switch {
	case os.IsNotExist(err):
		return nil
	case err != nil:
		return fmt.Errorf("output directory check failed: %w", err)
	case info.IsDir():
		return errors.New("output directory already exists")
	}
	return errors.New("output path exists and is not a directory")
}

// RepositoryRoot returns the repository that holds the working directory.
func RepositoryRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("determine working directory: %w", err)
	}
	missing := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err != nil
	}
	for slices.ContainsFunc([]string{"go.mod", licenseFile, packagePath}, missing) {
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("repository root not found")
		}
		dir = parent
	}
	return dir, nil
}

func archiveName(version string, target platform) string {
	return fmt.Sprintf("pi-worker_%s_%s_%s.tar.gz", version, target.GOOS, target.GOARCH)
}

// writeChecksums writes checksums.txt in the format of sha256sum, in name order.
func writeChecksums(dir string, archives []string) error {
	slices.Sort(archives)
	var lines []byte
	for _, name := range archives {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return fmt.Errorf("read archive %s for checksum: %w", name, err)
		}
		lines = fmt.Appendf(lines, "%x  %s\n", sha256.Sum256(data), name)
	}
	if err := os.WriteFile(filepath.Join(dir, "checksums.txt"), lines, 0o644); err != nil {
		return fmt.Errorf("write checksums: %w", err)
	}
	return nil
}
