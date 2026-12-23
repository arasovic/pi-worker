//go:build darwin || linux

package workerhost

import (
	"encoding/json"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
)

// runTimeout bounds one worker run: a hung run fails fast.
const runTimeout = 30 * time.Second

const retryWarning = "startup succeeded on attempt 2/3 after unavailable startup failure"

// retryOnce makes Pi's first model listing fail, so that the worker starts it
// a second time.
func retryOnce(s *script.Script) {
	if s.TriggerSequences == nil {
		s.TriggerSequences = map[string][][]script.Step{}
	}
	s.TriggerSequences["get_available_models"] = [][]script.Step{
		{{Response: &script.Response{Success: false, Error: "temporary catalog outage"}}},
		{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[{"provider":"acme","id":"m-1"}]}`)}}},
	}
}

func testExe(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	return exe
}

// servingAdapter returns an adapter whose hosts run Serve against the fake Pi.
func servingAdapter(t *testing.T) *Adapter {
	t.Helper()
	t.Setenv(modeEnv, "serve")
	return NewAdapter(Config{RoleExecutable: testExe(t), PiExecutable: bgtest.FakePi(t)})
}

func adapterRequest(workspace string) pi.WorkerRequest {
	return pi.WorkerRequest{Model: "acme/m-1", Prompt: "run the focused task", Workspace: workspace, WorkerID: 1}
}

// hostRequest is a request the fake Pi can run.
func hostRequest(t *testing.T) request {
	t.Helper()
	req := validRequest()
	req.workspace = t.TempDir()
	req.piExecutable = bgtest.FakePi(t)
	return req
}

// served is a handler running in this process, seen from the parent.
type served struct {
	server    *server
	request   *os.File // parent -> host
	response  *os.File // host -> parent
	ownership *os.File // parent -> host
	done      chan error
	result    pi.WorkerResult // valid once done delivered
}

// newServed opens the three pipes. The handler starts with start.
func newServed(t *testing.T) *served {
	t.Helper()
	open := func() (*os.File, *os.File) {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatalf("pipe: %v", err)
		}
		t.Cleanup(func() { r.Close(); w.Close() })
		return r, w
	}
	requestReader, requestWriter := open()
	responseReader, responseWriter := open()
	ownershipReader, ownershipWriter := open()
	return &served{
		server:    newServer(&roleproc.Child{Request: requestReader, Response: responseWriter, Ownership: ownershipReader}),
		request:   requestWriter,
		response:  responseReader,
		ownership: ownershipWriter,
		done:      make(chan error, 1),
	}
}

func (s *served) start() {
	go func() {
		result, err := s.server.serve()
		s.result = result
		s.done <- err
	}()
}

func (s *served) send(t *testing.T, req request) {
	t.Helper()
	payload, err := encodeRequest(req)
	if err != nil {
		t.Fatalf("encodeRequest: %v", err)
	}
	if err := roleproc.WriteFrame(s.request, payload, roleproc.FrameLimit); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
}

// wait returns the handler's error.
func (s *served) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-s.done:
		return err
	case <-time.After(20 * time.Second):
		t.Fatal("the handler did not return")
		return nil
	}
}

func readFrame(t *testing.T, f *os.File) response {
	t.Helper()
	if err := f.SetReadDeadline(time.Now().Add(20 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	payload, err := roleproc.ReadFrame(f, roleproc.FrameLimit)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	frame, err := decodeResponse(payload)
	if err != nil {
		t.Fatalf("decodeResponse: %v", err)
	}
	return frame
}

// readResult skips the progress frames.
func readResult(t *testing.T, f *os.File) pi.WorkerResult {
	t.Helper()
	for {
		if frame := readFrame(t, f); frame.kind == frameResult {
			return frame.result
		}
	}
}

// leakCheck returns a check that no goroutine or descriptor was left behind.
func leakCheck(t *testing.T) func() {
	t.Helper()
	fds, goroutines := bgtest.CountFDs(), runtime.NumGoroutine()
	return func() {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for runtime.NumGoroutine() > goroutines && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if got := runtime.NumGoroutine(); got > goroutines {
			t.Errorf("goroutines = %d, want at most %d", got, goroutines)
		}
		if got := bgtest.CountFDs(); fds > 0 && got > fds {
			t.Errorf("open fds = %d, want at most %d", got, fds)
		}
	}
}
