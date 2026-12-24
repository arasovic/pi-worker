//go:build darwin || linux

package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/pi"
)

// TestLeftoverHelperProcess is the detached child of the tests below.
func TestLeftoverHelperProcess(t *testing.T) {
	if os.Getenv("PI_WORKER_LEFTOVER_TEST_HELPER") != "1" {
		return
	}
	time.Sleep(60 * time.Second)
}

// startHelper starts this test binary in a session of its own, with argv0 as
// argument zero, and kills it when the test ends. extra goes first in its
// environment.
func startHelper(t *testing.T, argv0 string, extra ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestLeftoverHelperProcess$")
	cmd.Args[0] = argv0
	cmd.Env = append(extra, "PI_WORKER_LEFTOVER_TEST_HELPER=1")
	for _, entry := range os.Environ() {
		if len(extra) == 0 || !strings.HasPrefix(entry, runMarkerEnv+"=") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})
	return cmd
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

func TestFindRunProcesses(t *testing.T) {
	// Unique, so that a second run of this test on the machine is not found.
	id := fmt.Sprintf("leftover-%s-%d", t.Name(), os.Getpid())
	since := time.Now()
	marked := startHelper(t, os.Args[0], runMarkerEnv+"="+id)
	startHelper(t, os.Args[0], runMarkerEnv+"="+id+"x")
	startHelper(t, os.Args[0])

	var found []LeftoverProcess
	waitFor(t, "the marked helper", func() bool {
		found = findRunProcesses(id, since, defaultProcessEnviron)
		return len(found) > 0
	})
	want := []LeftoverProcess{{PID: marked.Process.Pid, Name: filepath.Base(os.Args[0])}}
	if !reflect.DeepEqual(found, want) {
		t.Errorf("found %+v, want %+v", found, want)
	}

	// A process older than the run is skipped without reading it.
	got := findRunProcesses(id, time.Now().Add(time.Hour), func(int32) ([]string, error) {
		t.Error("read the environment of an older process")
		return nil, nil
	})
	if got != nil {
		t.Errorf("found %+v after the run, want none", got)
	}
}

// An empty argv[0] must not be taken for padding on macOS, which would skip
// the first environment entry.
func TestProcessEnvironReadsFirstEntryWithEmptyArgv0(t *testing.T) {
	marker := runMarkerEnv + "=argv0-" + t.Name()
	cmd := startHelper(t, "", marker)

	waitFor(t, "the first environment entry", func() bool {
		env, err := defaultProcessEnviron(int32(cmd.Process.Pid))
		return err == nil && slices.Contains(env, marker)
	})
}

func TestRunMarksItsProcessesAndReportsThoseLeft(t *testing.T) {
	for name, byCheck := range map[string]bool{"by a failed worker": false, "by an interrupted check": true} {
		t.Run(name, func(t *testing.T) {
			accepted := admitted(t, 1)
			var helper *exec.Cmd
			leaveHelper := func() {
				if got := os.Getenv(runMarkerEnv); got != accepted.RunID {
					t.Errorf("marker = %q, want %q", got, accepted.RunID)
				}
				helper = startHelper(t, os.Args[0]) // inherits the environment
			}
			worker := workerFunc(func(_ context.Context, req pi.WorkerRequest) pi.WorkerResult {
				if byCheck {
					return completed(req)
				}
				leaveHelper()
				return pi.WorkerResult{Model: req.Model, Status: pi.StatusFailed}
			})
			controller := New(worker, accepted)
			controller.runCheck = func(context.Context, string, []string) (Verification, error) {
				leaveHelper()
				return Verification{}, context.Canceled
			}
			req := validRequest("a")
			req.Verify = []string{"check"}

			result, err := controller.Run(context.Background(), req)

			if errors.Is(err, context.Canceled) != byCheck {
				t.Fatalf("error = %v, want one from the check: %v", err, byCheck)
			}
			want := []LeftoverProcess{{PID: helper.Process.Pid, Name: filepath.Base(os.Args[0])}}
			if !reflect.DeepEqual(result.LeftoverProcesses, want) {
				t.Errorf("leftovers = %+v, want %+v", result.LeftoverProcesses, want)
			}
		})
	}
}
