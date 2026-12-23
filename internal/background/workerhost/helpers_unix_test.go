//go:build darwin || linux

package workerhost

import (
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/shirou/gopsutil/v4/process"
)

// countStrings counts occurrences of want in values.
func countStrings(values []string, want string) int {
	n := 0
	for _, value := range values {
		if value == want {
			n++
		}
	}
	return n
}

// workerHostFixture is one real-pipe worker-host exchange viewed from
// the parent side. pipes carries the child-side transport ends that
// receiveWorkerHost takes ownership of — the request reader on fd 3, the
// response writer on fd 4, and the ownership reader on fd 5. The other
// three ends are exactly the handles a parent adapter holds. childDone
// is set once a handler goroutine is started over the fixture, and the
// cleanup waits for it (bounded) before closing anything, so the close
// never races the handler's own pipes close on a failing-test path.
// Cleanup closes every end the handler has not already closed.
type fixture struct {
	pipes           *roleproc.Child
	requestWriter   *os.File // parent -> host request pipe write end
	responseReader  *os.File // host -> parent response pipe read end
	ownershipWriter *os.File // parent -> host ownership pipe write end
	childFinished   <-chan struct{}
}

// newWorkerHostFixture creates one real os.Pipe per direction and wraps
// the child-side ends in the childRolePipes handed to the handler.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	requestReader, requestWriter, err := os.Pipe()
	if err != nil {
		t.Fatalf("create request pipe: %v", err)
	}
	responseReader, responseWriter, err := os.Pipe()
	if err != nil {
		requestReader.Close()
		requestWriter.Close()
		t.Fatalf("create response pipe: %v", err)
	}
	ownershipReader, ownershipWriter, err := os.Pipe()
	if err != nil {
		requestReader.Close()
		requestWriter.Close()
		responseReader.Close()
		responseWriter.Close()
		t.Fatalf("create ownership pipe: %v", err)
	}
	fx := &fixture{
		pipes: &roleproc.Child{
			Request:   requestReader,
			Response:  responseWriter,
			Ownership: ownershipReader,
		},
		requestWriter:   requestWriter,
		responseReader:  responseReader,
		ownershipWriter: ownershipWriter,
	}
	t.Cleanup(fx.close)
	return fx
}

// close releases every fixture end still open, ignoring errors: the
// child ends are normally already closed by the handler. When a handler
// goroutine was started over the fixture, the close first waits for it
// (bounded) so the handler's own pipes close finishes before this close
// reads the pipes struct; a handler stuck beyond the bound leaves the
// child ends it still owns untouched and only the parent ends are
// closed. Tests that assert no worker-host leak call close explicitly
// once the handler finished — before requireNoWorkerHostLeak, so the
// descriptor check never sees the fixture's own parent ends — and the
// t.Cleanup registration below then only backstops failing tests.
func (fx *fixture) close() {
	if fx.childFinished != nil {
		select {
		case <-fx.childFinished:
		case <-time.After(10 * time.Second):
			// The handler is stuck; the test is already failing. Never
			// touch the pipes the handler still owns.
			fx.pipes = nil
		}
	}
	if fx.pipes != nil {
		if fx.pipes.Request != nil {
			fx.pipes.Request.Close()
		}
		if fx.pipes.Response != nil {
			fx.pipes.Response.Close()
		}
		if fx.pipes.Ownership != nil {
			fx.pipes.Ownership.Close()
		}
	}
	if fx.requestWriter != nil {
		fx.requestWriter.Close()
	}
	if fx.responseReader != nil {
		fx.responseReader.Close()
	}
	if fx.ownershipWriter != nil {
		fx.ownershipWriter.Close()
	}
}

// workerHostChildOutcome carries one return of the child-side handler
// across a goroutine boundary.
type serveOutcome struct {
	exchange workerHostExchange
	err      error
}

// startWorkerHostChild runs receiveWorkerHost over the fixture's child
// ends on a fresh goroutine and returns the channel that receives the
// outcome. The fixture records a finished signal so its cleanup waits
// for the handler to return before closing anything.
func startServer(fx *fixture) <-chan serveOutcome {
	done := make(chan serveOutcome, 1)
	finished := make(chan struct{})
	fx.childFinished = finished
	go func() {
		defer close(finished)
		exchange, err := receiveWorkerHost(fx.pipes)
		done <- serveOutcome{exchange: exchange, err: err}
	}()
	return done
}

// waitWorkerHostChild blocks on done no longer than the bound and fails
// the test when the handler does not finish in time.
func waitServer(t *testing.T, done <-chan serveOutcome, bound time.Duration) serveOutcome {
	t.Helper()
	select {
	case out := <-done:
		return out
	case <-time.After(bound):
		t.Fatal("worker host child did not finish within the bounded wait")
		return serveOutcome{} // unreachable
	}
}

// sendWorkerHostRequest encodes req and writes exactly one request frame
// to the fixture request writer, which stays open.
func sendRequest(t *testing.T, fx *fixture, req request) {
	t.Helper()
	payload, err := encodeRequest(req)
	if err != nil {
		t.Fatalf("encode worker host request: %v", err)
	}
	if err := roleproc.WriteFrame(fx.requestWriter, payload, roleproc.FrameLimit); err != nil {
		t.Fatalf("write worker host request frame: %v", err)
	}
}

// readWorkerHostFrame reads exactly one response frame from the fixture
// response reader under a bounded read deadline and decodes it strictly.
func readResponse(t *testing.T, fx *fixture) response {
	t.Helper()
	if err := fx.responseReader.SetReadDeadline(time.Now().Add(fixtureReadBound)); err != nil {
		t.Fatalf("set response read deadline: %v", err)
	}
	payload, err := roleproc.ReadFrame(fx.responseReader, roleproc.FrameLimit)
	if err != nil {
		t.Fatalf("read worker host response frame: %v", err)
	}
	frame, err := decodeResponse(payload)
	if err != nil {
		t.Fatalf("decode worker host response frame: %v", err)
	}
	return frame
}

// workerHostFixtureReadBound bounds one frame read in worker-host tests.
const fixtureReadBound = 15 * time.Second

// warmUpGopsutilSelfProbe resolves this process's gopsutil identity and
// boot time before a fixture test measures its leak baseline: gopsutil's
// one-time /proc/cpuinfo read must happen here, outside the measured
// exchange, so the descriptor some Linux runtimes keep on that file is
// already counted in the baseline.
func warmUpGopsutilSelfProbe(t *testing.T) {
	t.Helper()
	self, err := process.NewProcess(int32(os.Getpid()))
	if err != nil {
		t.Fatalf("gopsutil self process: %v", err)
	}
	if _, err := self.CreateTime(); err != nil {
		t.Fatalf("gopsutil self boot time: %v", err)
	}
}

// requireNoWorkerHostLeak fails when goroutines or file descriptors grew
// across one worker-host operation: no goroutine or pipe end of a
// finished exchange may survive.
func requireNoLeak(t *testing.T, fdsBefore, gosBefore int) {
	t.Helper()
	deadline := time.Now().Add(1 * time.Second)
	for runtime.NumGoroutine() > gosBefore && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > gosBefore {
		t.Fatalf("goroutine growth across worker host exchange: before %d, after %d", gosBefore, got)
	}
	if fdsBefore > 0 {
		if after := bgtest.CountFDs(); after > fdsBefore {
			t.Fatalf("fd growth across worker host exchange: before %d, after %d", fdsBefore, after)
		}
	}
}
