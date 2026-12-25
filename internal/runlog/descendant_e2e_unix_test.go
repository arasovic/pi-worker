//go:build darwin || linux

package runlog

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/run"
)

const roleEnv = "PI_WORKER_RUNLOG_TEST_ROLE"

// TestHelperDetachedWorker is a worker that starts a descendant in a session of
// its own, prints its pid and waits, as Pi does for a command of its bash tool.
func TestHelperDetachedWorker(t *testing.T) {
	switch os.Getenv(roleEnv) {
	case "worker":
		child := exec.Command(os.Args[0], "-test.run=^TestHelperDetachedWorker$")
		child.Env = append(os.Environ(), roleEnv+"=descendant")
		child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := child.Start(); err != nil {
			os.Exit(1)
		}
		fmt.Println(child.Process.Pid)
		io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	case "descendant":
		time.Sleep(time.Minute)
		os.Exit(0)
	}
}

// The record has to name the descendant while the run is alive, because nothing
// links it to the run afterwards.
func TestSurvivorsFindsADetachedDescendantOfAKilledWorker(t *testing.T) {
	worker := exec.Command(os.Args[0], "-test.run=^TestHelperDetachedWorker$")
	worker.Env = append(os.Environ(), roleEnv+"=worker")
	worker.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := worker.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	stdout, err := worker.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { worker.Process.Kill() })
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("read the pid of the descendant: %v", err)
	}
	detached, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Kill(detached, syscall.SIGKILL) })

	machine := newScriptedMachine()
	machine.sweepEvery = 10 * time.Millisecond
	dir := t.TempDir()
	startedAt := time.Now()
	runDir := writeRunDir(t, dir, RunID(startedAt), nil)
	recorder, err := machine.startIn(runDir, startedAt, "/workspace", []run.Task{{Prompt: "p", Model: "acme/m-1"}})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	recorder.WorkerProcess(time.Now(), 1, worker.Process.Pid)
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		content, err := os.ReadFile(filepath.Join(runDir, RecordFileName))
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("no descendant line: %v: %s", err, content)
		}
		if strings.Contains(string(content), `"event":"descendant"`) {
			break
		}
	}
	worker.Process.Kill()
	worker.Wait()
	if err := recorder.Finish(time.Now(), &run.Result{}, nil); err != nil {
		t.Fatalf("Finish: %v", err)
	}

	got, err := machine.reader(dir).Survivors()
	if err != nil || len(got) != 1 || !slices.Contains(got[0].PIDs, detached) {
		t.Fatalf("Survivors = %v, %v, want the detached descendant %d", got, err, detached)
	}
}
