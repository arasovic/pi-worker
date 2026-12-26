//go:build darwin || linux

package workerhost

import (
	"encoding/binary"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/runlog"
)

func requireNoPi(t *testing.T, logPath string) {
	t.Helper()
	if _, err := os.Stat(logPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Pi was started: %v", err)
	}
}

func TestServeAnswersABadRequestWithoutStartingPi(t *testing.T) {
	for _, tc := range []struct {
		name string
		send func(t *testing.T, request *os.File) error
		want string
	}{
		{"no request", func(_ *testing.T, request *os.File) error { return request.Close() },
			"worker host: read request frame: EOF"},
		{"length above the limit", func(_ *testing.T, request *os.File) error {
			_, err := request.Write(binary.BigEndian.AppendUint32(nil, math.MaxUint32))
			return err
		}, "worker host: read request frame: frame payload exceeds limit"},
		{"not a request", func(_ *testing.T, request *os.File) error {
			return roleproc.WriteFrame(request, []byte("not a request"))
		}, "worker host: decode worker host request: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logPath := bgtest.UseFakePi(t, bgtest.HappyPath("never"))
			s := newServed(t)
			if err := tc.send(t, s.request); err != nil {
				t.Fatal(err)
			}
			s.start()
			result := readResult(t, s.response)
			if result.Status != pi.StatusFailed || !strings.Contains(result.Error, tc.want) {
				t.Errorf("result = %+v, want failed with %q", result, tc.want)
			}
			if err := s.wait(t); err != nil {
				t.Errorf("serve: %v", err)
			}
			requireNoPi(t, logPath)
		})
	}
}

// A spawned host whose parent dies in the middle of the request ends the read,
// answers once and exits. This needs non-blocking inherited descriptors.
func TestSpawnedHostOwnerLossEndsAHalfSentRequest(t *testing.T) {
	logPath := bgtest.UseFakePi(t, bgtest.HappyPath("never"))
	t.Setenv(modeEnv, "serve")
	var pipes [3][2]*os.File
	for i := range pipes {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatalf("pipe: %v", err)
		}
		t.Cleanup(func() { r.Close(); w.Close() })
		pipes[i] = [2]*os.File{r, w}
	}
	request, response, ownership := pipes[0], pipes[1], pipes[2]
	cmd := exec.Command(testExe(t), string(roleproc.WorkerHost))
	cmd.ExtraFiles = []*os.File{request[0], response[1], ownership[0]}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	// The request writer stays open, so only owner loss can end the read.
	half := append(binary.BigEndian.AppendUint32(nil, 1<<20), make([]byte, 4096)...)
	if _, err := request[1].Write(half); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := ownership[1].Close(); err != nil {
		t.Fatalf("close ownership: %v", err)
	}
	result := readFrame(t, response[0]).result
	if result.Status != pi.StatusCancelled || !strings.Contains(result.Error, "ownership lost before the request completed") {
		t.Fatalf("result = %+v, want cancelled by owner loss", result)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("exit = %v, want success", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the host did not exit")
	}
	requireNoPi(t, logPath)
}

// The owner is gone and cannot be told. The host still cleans up its Pi.
func TestServeCleansUpWhenTheResponsePipeBreaks(t *testing.T) {
	bgtest.UseFakePi(t, bgtest.StuckPath())
	pidPath := filepath.Join(t.TempDir(), "pi.pid")
	t.Setenv("FAKEPI_PIDFILE", pidPath)
	s := newServed(t)
	req := hostRequest(t)
	s.send(t, req)
	s.start()

	// Read both progress frames, so that the result is the next write.
	start := readFrame(t, s.response)
	activity := readFrame(t, s.response)
	piPID := bgtest.ReadPIDFile(t, pidPath)
	if start.kind != frameProcessStart || start.pid != piPID || start.workerID != req.workerID || activity.kind != frameActivity {
		t.Fatalf("frames = %+v, %+v, want the start of pid %d and one activity", start, activity, piPID)
	}
	if err := errors.Join(s.response.Close(), s.ownership.Close()); err != nil {
		t.Fatal(err)
	}
	if err := s.wait(t); err == nil || !strings.Contains(err.Error(), "write terminal result frame") {
		t.Fatalf("serve = %v, want a result that could not be written", err)
	}
	bgtest.WaitProcessGone(t, piPID)
}

// A parent that stops reading cannot keep a host alive: each write is bounded.
func TestSpawnedHostExitsWhenItsResultIsNotRead(t *testing.T) {
	t.Setenv(modeEnv, "serve with a short write grace")
	bgtest.UseFakePi(t, bgtest.HappyPath(strings.Repeat("x", 256<<10)))
	pidPath := filepath.Join(t.TempDir(), "pi.pid")
	t.Setenv("FAKEPI_PIDFILE", pidPath)
	host, err := roleproc.Start(testExe(t), roleproc.WorkerHost, nil)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = host.Close() })
	payload, err := encodeRequest(hostRequest(t))
	if err != nil {
		t.Fatalf("encodeRequest: %v", err)
	}
	if err := host.Send(payload); err != nil {
		t.Fatalf("Send: %v", err)
	}
	bgtest.WaitProcessGone(t, bgtest.ReadPIDFile(t, pidPath))
	if err := host.CloseOwnership(); err != nil {
		t.Fatalf("CloseOwnership: %v", err)
	}

	exited := make(chan error, 1)
	go func() { exited <- host.Wait() }()
	select {
	case err := <-exited:
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != roleproc.ExitExchangeFailed {
			t.Fatalf("exit = %v, want code %d", err, roleproc.ExitExchangeFailed)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the host did not exit")
	}
}

// A run keeps going without its debug log or transcript and says so, after any
// warning it already had. A host never writes into something it did not make.
func TestServeWarnsWhenARunFileIsUnavailable(t *testing.T) {
	sc := bgtest.HappyPath("answer")
	retryOnce(sc)
	bgtest.UseFakePi(t, sc)
	runDir := filepath.Join(t.TempDir(), "20260930T120000Z-1")
	req := hostRequest(t)
	req.transcriptDir = filepath.Join(runDir, "worker-1")
	req.debugLog, req.debugStart = filepath.Join(runDir, runlog.DebugLogFileName), time.Now().UTC()
	// Both paths already exist as directories.
	for _, dir := range []string{req.transcriptDir, req.debugLog} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	s := newServed(t)
	s.send(t, req)
	s.start()
	result := readResult(t, s.response)
	if err := s.wait(t); err != nil {
		t.Fatalf("serve: %v", err)
	}
	warnings := strings.Split(result.Warning, "; ")
	if result.Status != pi.StatusCompleted || result.Transcript != "" || len(warnings) != 3 || warnings[0] != retryWarning ||
		!strings.HasPrefix(warnings[1], "debug log unavailable: ") || !strings.HasPrefix(warnings[2], "transcript unavailable: ") {
		t.Fatalf("result = %+v, want completed with three warnings", result)
	}
	if entries, err := os.ReadDir(req.transcriptDir); err != nil || len(entries) != 0 {
		t.Fatalf("existing directory = %v, %v, want it untouched", entries, err)
	}
}

func TestOpenDebugTakesOnlyARegularFile(t *testing.T) {
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("kept\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, plant := range map[string]func(path string) error{
		"symbolic link": func(path string) error { return os.Symlink(target, path) },
		"named pipe":    func(path string) error { return syscall.Mkfifo(path, 0o600) },
		"directory":     func(path string) error { return os.Mkdir(path, 0o700) },
	} {
		req := request{debugLog: filepath.Join(t.TempDir(), runlog.DebugLogFileName)}
		if err := plant(req.debugLog); err != nil {
			t.Fatal(err)
		}
		sink, closeDebug, err := openDebug(req)
		closeDebug()
		if sink != nil || err == nil {
			t.Errorf("%s: openDebug = %v, %v, want a refusal", name, sink, err)
		}
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "kept\n" {
		t.Errorf("link target = %q, %v, want it untouched", data, err)
	}
}

// Owner loss at any point of a run cancels it and cleans up Pi.
func TestServeOwnerLossRace(t *testing.T) {
	for i := range 3 {
		checkLeaks := bgtest.LeakCheck(t)
		bgtest.UseFakePi(t, bgtest.StuckPath())
		pidPath := filepath.Join(t.TempDir(), "pi.pid")
		t.Setenv("FAKEPI_PIDFILE", pidPath)
		s := newServed(t)
		s.send(t, hostRequest(t))
		s.start()
		piPID := bgtest.ReadPIDFile(t, pidPath)
		time.Sleep(time.Duration(i) * 15 * time.Millisecond)
		if err := s.ownership.Close(); err != nil {
			t.Fatal(err)
		}
		if result := readResult(t, s.response); result.Status != pi.StatusCancelled {
			t.Fatalf("round %d: result = %+v, want cancelled", i, result)
		}
		if err := s.wait(t); err != nil {
			t.Fatalf("round %d: serve: %v", i, err)
		}
		bgtest.WaitProcessGone(t, piPID)
		s.request.Close()
		s.response.Close()
		checkLeaks()
	}
}
