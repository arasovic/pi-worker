package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/releaseartifact"
	"github.com/arasovic/pi-worker/internal/releasenotice"
)

const testCommit = "0123456789abcdef0123456789abcdef01234567"

var testArgs = []string{"--version", "v0.1.0", "--commit", testCommit, "--build-date", "2026-08-11T00:00:00Z", "--output", "out"}

// The steps of a release, in order.
const (
	stepTopLevel = "git rev-parse --show-toplevel"
	stepStatus   = "git status --short --untracked-files=all"
	stepHead     = "git rev-parse HEAD"
	stepModules  = "go mod verify"
	stepCache    = "module cache"
	stepNotices  = "verify notices"
	stepBuild    = "build"
)

var steps = []string{stepTopLevel, stepStatus, stepHead, stepModules, stepCache, stepNotices, stepBuild}

type answer struct {
	output string
	err    error
}

// fakeReleaser passes every step for the repository at root, except where
// answers says otherwise. It records the steps that run.
func fakeReleaser(t *testing.T, root string, answers map[string]answer) (releaser, *[]string) {
	t.Helper()
	ran := &[]string{}
	reply := func(step string) (string, error) {
		*ran = append(*ran, step)
		if a, ok := answers[step]; ok {
			return a.output, a.err
		}
		return map[string]string{stepTopLevel: root, stepHead: testCommit}[step], nil
	}
	return releaser{
		gitOutput: func(cmd *exec.Cmd) ([]byte, error) {
			if len(cmd.Args) < 4 || !slices.Equal(cmd.Args[:3], []string{"git", "-C", root}) {
				t.Errorf("git command = %q, want one in %q", cmd.Args, root)
				return nil, errors.New("unwanted command")
			}
			for _, entry := range cmd.Env {
				if strings.HasPrefix(entry, "GIT_") && strings.HasSuffix(entry, "=redirected") {
					t.Errorf("git environment holds %q", entry)
				}
			}
			if !slices.ContainsFunc(cmd.Env, func(entry string) bool { return strings.HasPrefix(entry, "PATH=") }) {
				t.Errorf("git environment lost PATH")
			}
			out, err := reply("git " + strings.Join(cmd.Args[3:], " "))
			return []byte(out + "\n"), err
		},
		runGo: func(_ context.Context, args ...string) error {
			if want := []string{"-C", root, "mod", "verify"}; !slices.Equal(args, want) {
				t.Errorf("go arguments = %q, want %q", args, want)
			}
			_, err := reply(stepModules)
			return err
		},
		moduleCache: func(context.Context) (string, error) {
			_, err := reply(stepCache)
			return "modcache", err
		},
		verifyNotices: func(content []byte, cache string) error {
			committed, err := os.ReadFile(filepath.Join(root, "THIRD_PARTY_NOTICES"))
			if err != nil || string(content) != string(committed) || cache != "modcache" {
				t.Errorf("verifyNotices got %d bytes and cache %q, want the notices of %q", len(content), cache, root)
			}
			_, err = reply(stepNotices)
			return err
		},
		build: func(_ context.Context, got releaseartifact.Options) error {
			want := releaseartifact.Options{Version: "v0.1.0", Commit: testCommit, BuildDate: time.Date(2026, 8, 11, 0, 0, 0, 0, time.UTC), OutputDir: "out"}
			if got != want {
				t.Errorf("build options = %+v, want %+v", got, want)
			}
			_, err := reply(stepBuild)
			return err
		},
	}, ran
}

func TestReleaseRunsEveryCheckBeforeTheBuild(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	// Each of these would point git at another repository.
	for _, name := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR"} {
		t.Setenv(name, "redirected")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(root, "internal", "releaseartifact"))
	// git may spell the same directory in another way.
	r, ran := fakeReleaser(t, root, map[string]answer{stepTopLevel: {output: link}})

	if err := r.release(context.Background(), testArgs); err != nil {
		t.Fatalf("release() error = %v", err)
	}
	if !slices.Equal(*ran, steps) {
		t.Fatalf("steps = %q, want %q", *ran, steps)
	}
}

func TestReleaseStopsAtAFailedStep(t *testing.T) {
	root, err := releaseartifact.RepositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	forced := errors.New("forced failure")
	for _, test := range []struct {
		name, step string
		answer     answer
		want       string
	}{
		{"not a repository", stepTopLevel, answer{err: forced}, "verify git repository root: forced failure"},
		{"another top level", stepTopLevel, answer{output: t.TempDir()}, "does not match discovered root"},
		{"top level that is gone", stepTopLevel, answer{output: filepath.Join(root, "absent")}, "verify git repository root"},
		{"status fails", stepStatus, answer{err: forced}, "check git worktree: forced failure"},
		{"uncommitted or untracked file", stepStatus, answer{output: "?? nested/file.txt"}, "working tree has uncommitted changes"},
		{"HEAD fails", stepHead, answer{err: forced}, "resolve git HEAD: forced failure"},
		{"another HEAD", stepHead, answer{output: strings.Repeat("a", 40)}, "does not match repository HEAD"},
		{"changed module", stepModules, answer{err: forced}, "verify Go modules: forced failure"},
		{"no module cache", stepCache, answer{err: releasenotice.ErrEmptyModuleCache}, releasenotice.ErrEmptyModuleCache.Error()},
		{"module cache query fails", stepCache, answer{err: forced}, "query GOMODCACHE: forced failure"},
		{"outdated notices", stepNotices, answer{err: forced}, "forced failure"},
		{"build fails", stepBuild, answer{err: forced}, "forced failure"},
	} {
		t.Run(test.name, func(t *testing.T) {
			r, ran := fakeReleaser(t, root, map[string]answer{test.step: test.answer})

			err := r.release(context.Background(), testArgs)

			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("release() error = %v, want one containing %q", err, test.want)
			}
			if want := steps[:slices.Index(steps, test.step)+1]; !slices.Equal(*ran, want) {
				t.Errorf("steps = %q, want %q", *ran, want)
			}
		})
	}
}

func TestReleaseRefusesArguments(t *testing.T) {
	// with returns testArgs with the value of one flag replaced.
	with := func(flag, value string) []string {
		args := slices.Clone(testArgs)
		args[slices.Index(args, flag)+1] = value
		return args
	}
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{"no version", testArgs[2:], "--version is required"},
		{"empty commit", with("--commit", ""), "--commit is required"},
		{"empty build date", with("--build-date", ""), "--build-date is required"},
		{"empty output", with("--output", ""), "--output is required"},
		{"date in another format", with("--build-date", "2026-08-11"), "--build-date: parsing time"},
		{"date outside UTC", with("--build-date", "2026-08-11T00:00:00-07:00"), "--build-date must be UTC"},
		{"extra argument", append(slices.Clone(testArgs), "extra"), "usage: release --version"},
		{"unknown flag", []string{"--force"}, "flag provided but not defined"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := releaser{}.release(context.Background(), test.args)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("release() error = %v, want one containing %q", err, test.want)
			}
		})
	}
}
