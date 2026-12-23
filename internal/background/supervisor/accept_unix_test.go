//go:build darwin || linux

package supervisor

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/run"
)

// exchange is receiveStart over real pipes, seen from the starter. The starter
// keeps its request end open unless a test closes it.
type exchange struct {
	pipes    *roleproc.Child // the supervisor's ends, which receiveStart closes
	request  *os.File
	response *os.File
	done     chan struct{}
	result   startResult // valid once done is closed
	err      error
}

func newExchange(t *testing.T) *exchange {
	t.Helper()
	open := func() (*os.File, *os.File) {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { r.Close(); w.Close() })
		return r, w
	}
	requestReader, requestWriter := open()
	responseReader, responseWriter := open()
	deadline := time.Now().Add(10 * time.Second)
	if err := errors.Join(requestWriter.SetWriteDeadline(deadline), responseReader.SetReadDeadline(deadline)); err != nil {
		t.Fatal(err)
	}
	return &exchange{
		pipes:    &roleproc.Child{Request: requestReader, Response: responseWriter},
		request:  requestWriter,
		response: responseReader,
		done:     make(chan struct{}),
	}
}

func (x *exchange) serve(prepare prepareFunc) {
	go func() {
		defer close(x.done)
		x.result, x.err = receiveStartWith(x.pipes, prepare)
	}()
}

func (x *exchange) send(t *testing.T, payload []byte) {
	t.Helper()
	if err := roleproc.WriteFrame(x.request, payload, roleproc.FrameLimit); err != nil {
		t.Fatalf("write request: %v", err)
	}
}

// reply reads the one reply frame.
func (x *exchange) reply(t *testing.T) ([]byte, reply) {
	t.Helper()
	payload, err := roleproc.ReadFrame(x.response, roleproc.FrameLimit)
	if err != nil {
		t.Fatalf("read reply: %v", err)
	}
	answer, err := decodeReply(payload)
	if err != nil {
		t.Fatal(err)
	}
	return payload, answer
}

func (x *exchange) wait(t *testing.T) (startResult, error) {
	t.Helper()
	select {
	case <-x.done:
		return x.result, x.err
	case <-time.After(10 * time.Second):
		t.Fatal("the exchange waits for more than one request frame")
		return startResult{}, nil
	}
}

// requireClosed requires that the reply was the only one and that the
// supervisor's ends are closed.
func (x *exchange) requireClosed(t *testing.T) {
	t.Helper()
	if _, err := roleproc.ReadFrame(x.response, roleproc.FrameLimit); !errors.Is(err, io.EOF) {
		t.Errorf("read after the reply = %v, want EOF", err)
	}
	if x.pipes.Request != nil || x.pipes.Response != nil {
		t.Errorf("pipes = %+v, want closed", x.pipes)
	}
}

func mustEncode(t *testing.T, req Request) []byte {
	t.Helper()
	payload, err := encodeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

// The run and its tickets are stored before the reply can be read, and the
// snapshot keeps only the projection of each task.
func TestReceiveStartAccepts(t *testing.T) {
	req := tempRootsRequest(t)
	req.Tasks[0].Prompt = bigUnicodePrompt()
	x := newExchange(t)
	x.serve(prepare)
	x.send(t, mustEncode(t, req))

	frame, answer := x.reply(t)
	disk, err := os.ReadFile(snapshotPath(req))
	if err != nil {
		t.Fatalf("snapshot at the time of the reply: %v", err)
	}
	requireTickets(t, req, os.Getpid())
	// The gate reaps by this identity, so the snapshot must name the same one.
	want := snapshot.ProcessIdentity{PID: os.Getpid(), CreateTime: bgtest.ReadAdmissionState(t, req.AdmissionRoot).Tickets[0].OwnerCreateTime}
	if answer.snapshot.Supervisor != want {
		t.Errorf("supervisor = %+v, want the ticket owner %+v", answer.snapshot.Supervisor, want)
	}

	result, err := x.wait(t)
	if err != nil || !result.accepted || result.preparation == nil {
		t.Fatalf("result = %+v, %v, want accepted", result, err)
	}
	if !reflect.DeepEqual(result.request, req) {
		t.Errorf("request = %+v, want %+v", result.request, req)
	}
	prepared := result.preparation.snapshot
	for i, task := range run.ProjectTasks(req.Tasks) {
		if !reflect.DeepEqual(prepared.Workers[i].Task, task) {
			t.Errorf("worker %d task = %+v, want the projection %+v", i+1, prepared.Workers[i].Task, task)
		}
	}
	stored, err := result.preparation.store.Load(req.RunID)
	if err != nil || !equalSnapshots(stored, prepared) || !equalSnapshots(answer.snapshot, prepared) {
		t.Errorf("stored = %+v, %v, reply = %+v, want both equal to %+v", stored, err, answer.snapshot, prepared)
	}
	requireNoDataBytes(t, frame, disk)
	x.requireClosed(t)
	// The starter's ends are not the supervisor's to close.
	if err := errors.Join(x.request.Close(), x.response.Close()); err != nil {
		t.Errorf("close starter ends: %v", err)
	}
}

// A request that does not lead to an accepted run is answered with one
// rejection, after the preparation is rolled back.
func TestReceiveStartRejects(t *testing.T) {
	injected := errors.New("injected prepare failure")
	// preparedThen prepares for real and then fails the way prepare can.
	preparedThen := func(change func(*testing.T, Request, *preparation), cause error) func(*testing.T) prepareFunc {
		return func(t *testing.T) prepareFunc {
			return func(req Request) (*preparation, error) {
				prep, err := prepare(req)
				if err != nil {
					t.Errorf("prepare: %v", err)
					return nil, err
				}
				change(t, req, prep)
				return prep, cause
			}
		}
	}
	unchanged := func(*testing.T, Request, *preparation) {}
	for _, tc := range []struct {
		name    string
		payload string // sent instead of a valid request
		silent  bool   // the request pipe closes without a frame
		prepare func(*testing.T) prepareFunc
		reason  string
		exact   bool   // the reason holds nothing but the cause
		err     string // "" when the rejection says everything
		kept    bool   // the rollback could not finish
	}{
		{name: "no request", silent: true, reason: "read request frame", err: "read request frame"},
		{name: "not a request", payload: "{}", reason: "schemaVersion must be 1"},
		{name: "nothing stored", reason: injected.Error(), exact: true, prepare: func(*testing.T) prepareFunc {
			return func(Request) (*preparation, error) { return nil, injected }
		}},
		{name: "stored and then failed", reason: injected.Error(), exact: true, prepare: preparedThen(unchanged, injected)},
		{name: "snapshot cannot be sent", reason: "encode accepted reply frame", err: "encode accepted reply frame",
			prepare: preparedThen(func(_ *testing.T, _ Request, prep *preparation) { prep.snapshot.State = snapshot.RunRunning }, nil)},
		{name: "rollback fails", reason: "remove accepted snapshot", err: injected.Error(), kept: true,
			prepare: preparedThen(func(t *testing.T, req Request, _ *preparation) {
				// The store removes a run directory only when it holds nothing else.
				extra := filepath.Join(req.BackgroundRoot, req.RunID, "extra")
				if err := os.WriteFile(extra, nil, 0o600); err != nil {
					t.Error(err)
				}
			}, injected)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := tempRootsRequest(t)
			x := newExchange(t)
			with := prepareFunc(prepare)
			if tc.prepare != nil {
				with = tc.prepare(t)
			}
			x.serve(with)
			switch {
			case tc.silent:
				x.request.Close()
			case tc.payload != "":
				x.send(t, []byte(tc.payload))
			default:
				x.send(t, mustEncode(t, req))
			}

			_, answer := x.reply(t)
			result, err := x.wait(t)
			if answer.accepted() || result.accepted || (result.preparation != nil) != tc.kept {
				t.Fatalf("reply = %+v, result = %+v, want a rejection", answer, result)
			}
			if !strings.Contains(answer.reason, tc.reason) || (tc.exact && answer.reason != tc.reason) {
				t.Errorf("reason = %q, want %q", answer.reason, tc.reason)
			}
			if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Errorf("error = %v, want %q", err, tc.err)
			}
			x.requireClosed(t)
			requireNoTickets(t, req.AdmissionRoot)
			if !tc.kept {
				requireDirEmpty(t, req.BackgroundRoot)
				return
			}
			// One rollback was tried, the starter got the whole history, and
			// the caller can finish once the obstacle is gone.
			if answer.reason != err.Error() || strings.Count(err.Error(), "remove accepted snapshot") != 1 {
				t.Errorf("reason = %q, error = %q, want the same single attempt", answer.reason, err)
			}
			if err := os.Remove(filepath.Join(req.BackgroundRoot, req.RunID, "extra")); err != nil {
				t.Fatal(err)
			}
			if err := result.preparation.rollback(); err != nil {
				t.Fatalf("second rollback: %v", err)
			}
			requireDirEmpty(t, req.BackgroundRoot)
		})
	}
}

// A rejection that cannot be sent is reported beside its cause.
func TestReceiveStartReportsAnUnsentRejection(t *testing.T) {
	injected := errors.New("injected prepare failure")
	x := newExchange(t)
	x.response.Close()
	x.serve(func(Request) (*preparation, error) { return nil, injected })
	x.send(t, mustEncode(t, validStartRequest()))
	result, err := x.wait(t)
	if result.accepted || !errors.Is(err, injected) || !strings.Contains(err.Error(), "write rejection frame") ||
		!errors.Is(err, syscall.EPIPE) {
		t.Fatalf("result = %+v, %v, want the cause and the broken pipe", result, err)
	}
}

// A run whose accepted reply does not get through is rolled back. A rejection
// follows only when nothing of that reply was sent.
func TestReceiveStartRollsBackAnUnsentAcceptance(t *testing.T) {
	for _, tc := range []struct {
		name     string
		read     int // bytes of the reply the starter takes before it closes
		rejected bool
	}{
		{"nothing sent", 0, true},
		{"part sent", 8, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := tempRootsRequest(t)
			// Long data paths make the reply larger than a pipe buffer, so
			// that its write is still blocked when the pipe breaks.
			for i := range 16 {
				path := "in/" + string(rune('a'+i)) + strings.Repeat("p", 20000)
				req.Tasks[0].Data = append(req.Tasks[0].Data, run.DataFile{Path: path, Content: []byte{1}})
			}
			x := newExchange(t)
			if tc.read == 0 {
				x.response.Close()
			}
			x.serve(prepare)
			x.send(t, mustEncode(t, req))
			if tc.read > 0 {
				if _, err := io.ReadFull(x.response, make([]byte, tc.read)); err != nil {
					t.Fatal(err)
				}
				x.response.Close()
			}

			result, err := x.wait(t)
			if result.accepted || result.preparation != nil || !errors.Is(err, syscall.EPIPE) {
				t.Fatalf("result = %+v, %v, want a rolled-back run and EPIPE", result, err)
			}
			if got := strings.Contains(err.Error(), "write rejection frame"); got != tc.rejected {
				t.Errorf("error = %q, rejection attempted = %v, want %v", err, got, tc.rejected)
			}
			requireDirEmpty(t, req.BackgroundRoot)
			requireNoTickets(t, req.AdmissionRoot)
		})
	}
}

// Once the reply is on the wire the run belongs to the supervisor, whatever
// cleanup fails afterwards.
func TestReceiveStartStaysAcceptedWhenCleanupFails(t *testing.T) {
	req := tempRootsRequest(t)
	x := newExchange(t)
	x.serve(func(got Request) (*preparation, error) {
		prep, err := prepare(got)
		if err != nil {
			return prep, err
		}
		// The deferred close of an already closed pipe fails.
		return prep, x.pipes.Request.Close()
	})
	x.send(t, mustEncode(t, req))
	_, answer := x.reply(t)
	result, err := x.wait(t)
	if !answer.accepted() || !result.accepted || result.preparation == nil {
		t.Fatalf("reply = %+v, result = %+v, want accepted", answer, result)
	}
	if err == nil || !strings.Contains(err.Error(), "close request fd") {
		t.Errorf("error = %v, want the failed close", err)
	}
	requireTickets(t, req, os.Getpid())
	if _, err := os.Stat(snapshotPath(req)); err != nil {
		t.Errorf("snapshot: %v", err)
	}
}
