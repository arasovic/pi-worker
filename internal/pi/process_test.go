package pi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
)

func TestProcessLaunch(t *testing.T) {
	const writeTools = "read,grep,find,ls,edit,write,bash"
	transcriptDir := newTranscriptDir(t)
	tests := []struct {
		name  string
		start func(workspace string) (*piProcess, error)
		tools string
		keeps string // the caller's transcript directory, which Close leaves
	}{
		{"worker", func(ws string) (*piProcess, error) { return newWorkerProcess(fakePiBin, ws) }, writeTools, ""},
		{"catalog is read-only", func(ws string) (*piProcess, error) { return newCatalogProcess(fakePiBin, ws) }, "read,grep,find,ls", ""},
		{"transcript", func(ws string) (*piProcess, error) { return newTranscriptProcess(fakePiBin, ws, transcriptDir), nil }, writeTools, transcriptDir},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The child inherits the host environment without the worker reading it.
			t.Setenv("PI_WORKER_TEST_TOKEN", "test-only-value")
			t.Setenv("FAKEPI_ENV", "PI_WORKER_TEST_TOKEN")
			metaPath := filepath.Join(t.TempDir(), "meta.json")
			t.Setenv("FAKEPI_META", metaPath)
			workspace, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			proc, err := tt.start(workspace)
			if err != nil {
				t.Fatalf("new process: %v", err)
			}
			t.Cleanup(func() { _ = proc.Close() })
			if err := proc.Start(context.Background()); err != nil {
				t.Fatalf("start: %v", err)
			}
			meta := readMeta(t, metaPath)

			dir, name := tt.keeps, "pi-worker-20261001T101500Z-4242-worker-1"
			if dir == "" {
				// A temporary directory is unique, and so is the name taken from it.
				dir = proc.SessionDir()
				suffix, ok := strings.CutPrefix(filepath.Base(dir), "pi-worker-v0-")
				if !ok || suffix == "" {
					t.Fatalf("session directory = %q, want pi-worker-v0-<unique>", dir)
				}
				name = "pi-worker-" + suffix
			}
			want := []string{fakePiBin, "--mode", "rpc", "--session-dir", dir, "--name", name,
				"--no-context-files", "--no-extensions", "--no-skills", "--no-prompt-templates",
				"--no-themes", "--no-approve", "--tools", tt.tools}
			if !slices.Equal(meta.Argv, want) {
				t.Errorf("argv = %q, want %q", meta.Argv, want)
			}
			if meta.Cwd != workspace {
				t.Errorf("cwd = %q, want %q", meta.Cwd, workspace)
			}
			if proc.cmd.Env != nil || meta.Env["PI_WORKER_TEST_TOKEN"] != "test-only-value" {
				t.Error("child environment is not the inherited host environment")
			}
			if err := proc.Close(); err != nil {
				t.Fatalf("close: %v", err)
			}
			if _, err := os.Stat(dir); (err == nil) != (tt.keeps != "") {
				t.Errorf("session directory after Close: %v", err)
			}
		})
	}
}

// Pid and Running answer from any goroutine, and only while the child lives,
// because its number can be reused after the reap.
func TestProcessReportsPidOnlyWhileRunning(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "fakepi.pid")
	t.Setenv("FAKEPI_PIDFILE", pidFile)
	proc, err := newWorkerProcess(fakePiBin, t.TempDir())
	if err != nil {
		t.Fatalf("new process: %v", err)
	}
	t.Cleanup(func() { _ = proc.Close() })
	check := func(when string, running bool, pid int) {
		t.Helper()
		if gotRunning, gotPid := proc.Running(), proc.Pid(); gotRunning != running || gotPid != pid {
			t.Errorf("%s: Running, Pid = %v, %d, want %v, %d", when, gotRunning, gotPid, running, pid)
		}
	}
	check("before Start", false, 0)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := proc.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	check("after Start", true, readPIDFile(t, pidFile))

	done := make(chan struct{})
	var pollers sync.WaitGroup
	for range 8 {
		pollers.Add(1)
		go func() {
			defer pollers.Done()
			for {
				select {
				case <-done:
					return
				default:
					_, _ = proc.Running(), proc.Pid()
				}
			}
		}()
	}
	cancel()
	if err := proc.Wait(); err == nil {
		t.Error("Wait after cancellation = nil, want the kill")
	}
	close(done)
	pollers.Wait()
	check("after the reap", false, 0)
}

func TestProcessKillTreeSkipsAReapedChild(t *testing.T) {
	proc := &piProcess{
		started: true,
		reaped:  true,
		cmd:     &exec.Cmd{Process: &os.Process{Pid: 4242}},
		cont:    &childContainment{},
		terminate: func(*os.Process) error {
			t.Error("killTree used the pid of a reaped child")
			return nil
		},
	}
	proc.killTree()
}

// A second Close must not remove a path that may belong to someone else by now.
func TestProcessCloseIsIdempotent(t *testing.T) {
	proc, err := newWorkerProcess(fakePiBin, t.TempDir())
	if err != nil {
		t.Fatalf("new process: %v", err)
	}
	if err := proc.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := proc.Close(); err != nil {
		t.Fatalf("first close: %v", err)
	}
	if err := os.Mkdir(proc.SessionDir(), 0o700); err != nil {
		t.Fatalf("recreate session directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(proc.SessionDir()) })
	if err := proc.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if _, err := os.Stat(proc.SessionDir()); err != nil {
		t.Errorf("second close removed the directory again: %v", err)
	}
}

// The cancel callback can still be killing when Close starts. Several rounds
// give -race the interleavings.
func TestProcessCloseJoinsAnImmediateCancel(t *testing.T) {
	t.Setenv("FAKEPI_HOLD", "1")
	for range 5 {
		ctx, cancel := context.WithCancel(context.Background())
		proc, err := newWorkerProcess(fakePiBin, t.TempDir())
		if err != nil {
			t.Fatalf("new process: %v", err)
		}
		proc.closeGrace = 100 * time.Millisecond
		if err := proc.Start(ctx); err != nil {
			t.Fatalf("start: %v", err)
		}
		cancel()
		if err := proc.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}
		if err := proc.Wait(); err == nil {
			t.Fatal("holding child was not killed")
		}
	}
}

// openFDCount counts the descriptors this process holds.
func openFDCount(t *testing.T) int {
	t.Helper()
	// os.ReadDir fails on macOS, because it also inspects every entry.
	dir, err := os.Open("/dev/fd")
	if err != nil {
		t.Skipf("cannot enumerate open descriptors: %v", err)
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		t.Skipf("cannot enumerate open descriptors: %v", err)
	}
	return len(names)
}

func TestProcessFailedStartLeaksNothing(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	before := openFDCount(t)
	for range 5 {
		proc, err := newWorkerProcess(missing, t.TempDir())
		if err != nil {
			t.Fatalf("new process: %v", err)
		}
		if err := proc.Start(context.Background()); err == nil || proc.Running() {
			t.Fatalf("Start = %v, Running = %v, want a failed start", err, proc.Running())
		}
		if err := proc.Close(); err != nil {
			t.Fatalf("close after a failed start: %v", err)
		}
	}
	if after := openFDCount(t); after > before+2 {
		t.Errorf("open descriptors = %d, want about %d", after, before)
	}
}

// cmd.StdoutPipe closes at the child's exit and loses its last frame. The pipe
// is made by hand, so the frame stays readable after the reap.
func TestProcessStdoutStaysReadableAfterTheReap(t *testing.T) {
	proc := startScriptedPi(t, &script.Script{Triggers: map[string][]script.Step{
		"prompt": {reply(""), {Exit: true}},
	}})
	if err := newFrameWriter(proc.Stdin()).WriteFrame(request{Type: requestPrompt, Message: "hello"}); err != nil {
		t.Fatalf("write prompt: %v", err)
	}
	if err := proc.Wait(); err != nil {
		t.Fatalf("Wait = %v, want a clean exit", err)
	}
	in := newFrameReader(proc.Stdout(), maxFrameBytes)
	frame, err := in.ReadFrame()
	if err != nil || !bytes.Contains(frame, []byte(`"command":"prompt"`)) {
		t.Fatalf("frame = %s, %v, want the prompt response", frame, err)
	}
	if _, err := in.ReadFrame(); !errors.Is(err, io.EOF) {
		t.Errorf("second read = %v, want io.EOF", err)
	}
}
