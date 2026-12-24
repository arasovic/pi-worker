package releaseartifact

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const testCommit = "0123456789abcdef0123456789abcdef01234567"

func testOptions(t *testing.T) Options {
	t.Helper()
	return Options{Version: "v0.1.0", Commit: testCommit, BuildDate: testDate, OutputDir: filepath.Join(t.TempDir(), "dist")}
}

// outputArgument is the path that go build was told to write.
func outputArgument(cmd *exec.Cmd) string {
	return cmd.Args[slices.Index(cmd.Args, "-o")+1]
}

func TestValidateOptionsVersion(t *testing.T) {
	valid := []string{
		"v0.0.0", "v1.2.3", "v1.2.3-alpha", "v1.2.3-alpha.1", "v1.2.3-0", "v1.2.3-x.7.z",
		"v1.2.3+build", "v1.2.3+build.01", "v1.2.3-alpha+001", "v1.2.3-0A+build-9",
	}
	invalid := []string{
		"", "1.0.0", "v1", "v1.0", "v1.2.3.4", "v01.2.3", "v1.02.3", "v1.2.03", "v1.2.3-01", "v1.2.3-", "v1.2.3+",
		"v1.2.3-alpha..1", "v1.2.3+build..1", "v1.2.3_alpha", "v1.2.3-alpha_1", "v1.2.3-alpha+build+more", "v1.2.3-α",
	}
	options := testOptions(t)
	for _, version := range slices.Concat(valid, invalid) {
		options.Version = version
		err := validateOptions(options)
		if want := slices.Contains(valid, version); (err == nil) != want {
			t.Errorf("validateOptions(%q) error = %v, want valid = %v", version, err, want)
		}
	}
}

func TestBuildRefusesInvalidOptions(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	writeFile(t, file, "content")
	for _, test := range []struct {
		name string
		edit func(*Options)
		want string
	}{
		{"version", func(o *Options) { o.Version = "1.0.0" }, `invalid version "1.0.0"`},
		{"no commit", func(o *Options) { o.Commit = "" }, "invalid commit"},
		{"short commit", func(o *Options) { o.Commit = "012" }, "invalid commit"},
		{"commit that is not hex", func(o *Options) { o.Commit = strings.Repeat("z", 40) }, "invalid commit"},
		{"uppercase commit", func(o *Options) { o.Commit = strings.ToUpper(testCommit) }, "invalid commit"},
		{"date outside UTC", func(o *Options) { o.BuildDate = testDate.In(time.FixedZone("", 0)) }, "build date must be UTC"},
		{"no output directory", func(o *Options) { o.OutputDir = "" }, "output directory is required"},
		{"output directory exists", func(o *Options) { o.OutputDir = filepath.Dir(file) }, "already exists"},
		{"output path is a file", func(o *Options) { o.OutputDir = file }, "is not a directory"},
		{"output path below a file", func(o *Options) { o.OutputDir = filepath.Join(file, "dist") }, "output directory check failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			options := testOptions(t)
			test.edit(&options)
			build := newBuilder()
			build.run = func(*exec.Cmd) error {
				t.Error("a build command ran")
				return errors.New("unwanted command")
			}
			if err := build.build(context.Background(), options); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("build() error = %v, want one containing %q", err, test.want)
			}
		})
	}
}

// The npm package takes the archive names and checksums.txt as they are.
func TestBuildWritesArchivesAndChecksums(t *testing.T) {
	options := testOptions(t)
	root, err := RepositoryRoot()
	if err != nil {
		t.Fatalf("RepositoryRoot() error = %v", err)
	}
	var targets []string
	build := newBuilder()
	build.run = func(cmd *exec.Cmd) error {
		output := outputArgument(cmd)
		ldflags := "-s -w" +
			" -X github.com/arasovic/pi-worker/internal/buildinfo.Version=v0.1.0" +
			" -X github.com/arasovic/pi-worker/internal/buildinfo.Commit=" + testCommit +
			" -X github.com/arasovic/pi-worker/internal/buildinfo.BuildDate=2026-08-11T00:00:00Z"
		want := []string{"go", "build", "-trimpath", "-buildvcs=false", "-o", output, "-ldflags", ldflags, "./cmd/pi-worker"}
		if !slices.Equal(cmd.Args, want) || filepath.Base(output) != "pi-worker" || cmd.Dir != root {
			t.Errorf("command in %q = %q, want %q in %q", cmd.Dir, cmd.Args, want, root)
		}
		settings := slices.DeleteFunc(slices.Clone(cmd.Env), func(entry string) bool {
			return !strings.HasPrefix(entry, "GOOS=") && !strings.HasPrefix(entry, "GOARCH=") && !strings.HasPrefix(entry, "CGO_ENABLED=")
		})
		targets = append(targets, strings.Join(settings, " "))
		return os.WriteFile(output, []byte("binary of "+strings.Join(settings, " ")), 0o755)
	}

	if err := build.build(context.Background(), options); err != nil {
		t.Fatalf("build() error = %v", err)
	}

	wantTargets := []string{
		"GOOS=darwin GOARCH=arm64 CGO_ENABLED=0", "GOOS=darwin GOARCH=amd64 CGO_ENABLED=0",
		"GOOS=linux GOARCH=arm64 CGO_ENABLED=0", "GOOS=linux GOARCH=amd64 CGO_ENABLED=0",
	}
	if !slices.Equal(targets, wantTargets) {
		t.Errorf("targets = %q, want %q", targets, wantTargets)
	}
	var checksums strings.Builder
	for _, target := range []string{"darwin_amd64", "darwin_arm64", "linux_amd64", "linux_arm64"} {
		name := "pi-worker_v0.1.0_" + target + ".tar.gz"
		data := readFile(t, filepath.Join(options.OutputDir, name))
		fmt.Fprintf(&checksums, "%x  %s\n", sha256.Sum256([]byte(data)), name)
		system, arch, _ := strings.Cut(target, "_")
		_, files := readArchive(t, []byte(data))
		if want := "binary of GOOS=" + system + " GOARCH=" + arch + " CGO_ENABLED=0"; len(files) != 3 || files[2].data != want {
			t.Errorf("%s = %+v, want three files with %q", name, files, want)
		}
	}
	if got := readFile(t, filepath.Join(options.OutputDir, "checksums.txt")); got != checksums.String() {
		t.Errorf("checksums.txt = %q, want %q", got, checksums.String())
	}
	if info, err := os.Stat(options.OutputDir); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("output directory = %v, %v, want mode 0755", info, err)
	}
}

func TestBuildPublishesNothingWhenAStepFails(t *testing.T) {
	forced := errors.New("forced failure")
	for _, test := range []struct {
		name string
		step func(call int, outputDir string) error
		want string
		left []string
	}{
		{"second target does not compile", func(call int, _ string) error {
			if call == 2 {
				return forced
			}
			return nil
		}, "build darwin/amd64: forced failure", []string{}},
		{"output path is taken during the build", func(call int, outputDir string) error {
			if call == 4 {
				return os.WriteFile(outputDir, nil, 0o600)
			}
			return nil
		}, "publish output directory", []string{"dist"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			options := testOptions(t)
			calls := 0
			build := newBuilder()
			build.run = func(cmd *exec.Cmd) error {
				calls++
				writeFile(t, outputArgument(cmd), "binary")
				return test.step(calls, options.OutputDir)
			}

			if err := build.build(context.Background(), options); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("build() error = %v, want one containing %q", err, test.want)
			}

			entries, err := os.ReadDir(filepath.Dir(options.OutputDir))
			if err != nil {
				t.Fatal(err)
			}
			left := []string{}
			for _, entry := range entries {
				left = append(left, entry.Name())
			}
			if !slices.Equal(left, test.left) {
				t.Errorf("left beside the output = %q, want %q", left, test.left)
			}
		})
	}
}

// A setting of the host that changes the bytes of a build must not reach it.
func TestBuildEnvironmentFixesEverySetting(t *testing.T) {
	fixed := []string{
		"GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOWORK=off", "GOFLAGS=-mod=readonly", "GOENV=off",
		"GOTELEMETRY=off", "GOEXPERIMENT=none", "GOFIPS140=off", "GOAMD64=v1", "GOARM64=v8.0", "GOOS=linux",
		"GOARCH=arm64", "CGO_ENABLED=0",
	}
	kept := []string{"PATH=/bin", "GOFLAGSX=kept"}
	host := slices.Clone(kept)
	for _, setting := range fixed {
		key, _, _ := strings.Cut(setting, "=")
		host = append(host, key+"=host", key+"=again")
	}

	got := buildEnvironment(host, platform{GOOS: "linux", GOARCH: "arm64"})

	if want := append(kept, fixed...); !slices.Equal(got, want) {
		t.Fatalf("buildEnvironment() = %q, want %q", got, want)
	}
}
