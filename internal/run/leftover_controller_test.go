//go:build darwin || linux

package run

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/arasovic/pi-worker/internal/pi"
)

func TestControllerSetsRunMarkerBeforeWorkersStart(t *testing.T) {
	var seen string
	worker := &funcWorker{fn: func(_ context.Context, req pi.WorkerRequest) pi.WorkerResult {
		seen = os.Getenv(RunMarkerEnv)
		return pi.WorkerResult{Model: req.Model, Status: pi.StatusCompleted}
	}}
	accepted := admitted(t, 1)

	if _, err := New(worker, accepted).Run(context.Background(), validRequest("task-1")); err != nil {
		t.Fatalf("run: %v", err)
	}
	if seen != accepted.RunID {
		t.Fatalf("worker saw %q, want %q", seen, accepted.RunID)
	}
}

func TestControllerReportsLeftoverProcesses(t *testing.T) {
	for _, status := range []pi.Status{pi.StatusCompleted, pi.StatusFailed} {
		t.Run(string(status), func(t *testing.T) {
			var helper *exec.Cmd
			worker := &funcWorker{fn: func(_ context.Context, req pi.WorkerRequest) pi.WorkerResult {
				// The helper inherits this process's environment, marker included.
				helper = startLeftoverHelper(t, "")
				return pi.WorkerResult{Model: req.Model, Status: status}
			}}

			result, err := admittedRun(t, context.Background(), worker, validRequest("task-1"))
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			want := []LeftoverProcess{{PID: helper.Process.Pid, Name: filepath.Base(os.Args[0])}}
			if !reflect.DeepEqual(result.LeftoverProcesses, want) {
				t.Fatalf("LeftoverProcesses = %+v, want %+v", result.LeftoverProcesses, want)
			}
			data, err := json.Marshal(result)
			if err != nil {
				t.Fatalf("marshal result: %v", err)
			}
			if !strings.Contains(string(data), `"leftoverProcesses":[{"pid":`) {
				t.Fatalf("marshalled result missing leftoverProcesses: %s", data)
			}
		})
	}
}

func TestControllerOmitsLeftoverProcessesWhenNoneFound(t *testing.T) {
	result, err := admittedRun(t, context.Background(), newScriptedWorker(), validRequest("task-1"))
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	if strings.Contains(string(data), "leftoverProcesses") {
		t.Fatalf("marshalled result unexpectedly has leftoverProcesses: %s", data)
	}
}
