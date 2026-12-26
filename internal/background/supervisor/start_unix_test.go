//go:build darwin || linux

package supervisor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/background/snapshot"
)

// startTimeout bounds one handshake with a real child.
const startTimeout = 20 * time.Second

// failingChild reports a failed close from CloseRequest, and again from the
// Detach that repeats it, as a real role process does.
type failingChild struct{ child }

var errDetach = fmt.Errorf("role process detach: %w", os.ErrClosed)

func (c failingChild) CloseRequest() error { return errors.Join(c.child.CloseRequest(), os.ErrClosed) }
func (c failingChild) Detach() error       { return errors.Join(errDetach, c.child.Detach()) }

func failingCloses(start startFunc) startFunc {
	return func(executable string, r roleproc.Role) (child, error) {
		p, err := start(executable, r)
		if err != nil {
			return nil, err
		}
		return failingChild{p}, nil
	}
}

// An accepted supervisor is left running and owns the run, whatever fails on
// this side afterwards.
func TestStartDetachesAnAcceptedSupervisor(t *testing.T) {
	for _, tc := range []struct {
		name          string
		cancelOnReply bool
		failCloses    bool
		want          []string // substrings of the error, none for no error
	}{
		{name: "clean"},
		{name: "cancelled with the reply in hand", cancelOnReply: true},
		{name: "closing the request pipe and detaching fail", failCloses: true,
			want: []string{"close request writer", "detach accepted supervisor", "role process detach", "file already closed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(modeEnv, "accept")
			req := tempRootsRequest(t)
			req.Tasks[0].Prompt = bigUnicodePrompt()
			spawn, start := recordStart(t)
			if tc.failCloses {
				start = failingCloses(start)
			}
			checkLeaks := bgtest.LeakCheck(t)
			ctx, cancel := context.WithTimeout(context.Background(), startTimeout)
			defer cancel()
			s := starter{start: start}
			if tc.cancelOnReply {
				s.replyReceived = cancel
			}

			accepted, err := s.run(ctx, testExe(t), req)
			if accepted == nil || (err == nil) != (tc.want == nil) {
				t.Fatalf("run = %v, %v, want an accepted run", accepted, err)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want %q", err, want)
				}
			}
			if accepted.RunID != req.RunID || accepted.Supervisor.PID != spawn.pid || len(accepted.Workers) != len(req.Tasks) {
				t.Errorf("accepted = %+v, want run %s of supervisor %d", accepted, req.RunID, spawn.pid)
			}
			// The run is stored before the supervisor answers.
			store, err := snapshot.NewStore(req.BackgroundRoot)
			if err != nil {
				t.Fatal(err)
			}
			if stored, err := store.Load(req.RunID); err != nil || !equalSnapshots(stored, *accepted) {
				t.Errorf("stored = %+v, %v, want the accepted snapshot", stored, err)
			}
			requireTickets(t, req, spawn.pid)
			// Detach releases the process handle, which resets its pid.
			if got := spawn.proc.PID(); got != -1 {
				t.Errorf("handle pid = %d, want it released", got)
			}
			requireCleanExit(t, spawn.pid)
			checkLeaks()
		})
	}
}

// A start without an accepted answer kills and reaps the child and leaves no run
// behind. Tickets of a child that prepared stay until the gate reaps their dead
// owner.
func TestStartAbandonsARunItDoesNotSeeAccepted(t *testing.T) {
	for _, tc := range []struct {
		name       string
		mode       string // how the test binary answers
		prompt     string
		cancel     bool // cancel once the child runs
		occupied   bool // the run directory is already taken
		failCloses bool
		is         error
		want       []string
		tickets    bool
	}{
		{name: "exits at once", mode: "exit at once", want: []string{"start supervisor handoff"}},
		{name: "cancelled while sending", mode: "never answers", prompt: strings.Repeat("π", 1<<20),
			cancel: true, is: context.Canceled},
		{name: "cancelled while waiting", mode: "never answers", cancel: true, is: context.Canceled},
		{name: "cancelled as the child ends", mode: "exit at once", cancel: true, is: context.Canceled},
		{name: "rejected", mode: "accept", occupied: true, failCloses: true,
			want: []string{"supervisor rejected the start request", "already exists", "close request writer"}},
		{name: "rejected at length", mode: "long rejection", want: []string{"supervisor rejected the start request"}},
		{name: "reply is not a reply", mode: "malformed reply", tickets: true, want: []string{"start supervisor handoff: decode supervisor start reply: "}},
		{name: "reply is cut short", mode: "partial reply", tickets: true, failCloses: true,
			want: []string{"read reply frame", "unexpected EOF", "close request writer"}},
		{name: "reply answers another request", mode: "other workspace", tickets: true,
			want: []string{"bind accepted reply", `workspace "tampered" does not match request workspace "ws"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(modeEnv, tc.mode)
			req := tempRootsRequest(t)
			if tc.prompt != "" {
				req.Tasks[0].Prompt = tc.prompt
			}
			runDir := filepath.Join(req.BackgroundRoot, req.RunID)
			if tc.occupied {
				if err := os.WriteFile(runDir, []byte("taken"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			spawn, start := recordStart(t)
			if tc.failCloses {
				start = failingCloses(start)
			}
			checkLeaks := bgtest.LeakCheck(t)
			ctx, cancel := context.WithTimeout(context.Background(), startTimeout)
			defer cancel()
			if tc.cancel {
				go func() {
					<-spawn.ready
					time.Sleep(100 * time.Millisecond) // let the call block on the pipe
					cancel()
				}()
			}

			accepted, err := starter{start: start}.run(ctx, testExe(t), req)
			if accepted != nil || err == nil || (tc.is != nil && !errors.Is(err, tc.is)) {
				t.Fatalf("run = %v, %v, want a refused start (%v)", accepted, err, tc.is)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want %q", err, want)
				}
			}
			if len(err.Error()) > maxRejectionReason+200 {
				t.Errorf("error is %d bytes, want the child's reason capped", len(err.Error()))
			}
			requireGone(t, spawn.pid)
			if tc.occupied {
				if data, err := os.ReadFile(runDir); string(data) != "taken" || !slices.Equal(dirNames(t, req.BackgroundRoot), []string{req.RunID}) {
					t.Errorf("run directory entry = %q, %v, want it untouched", data, err)
				}
			} else {
				requireDirEmpty(t, req.BackgroundRoot)
			}
			if tc.tickets {
				requireTickets(t, req, spawn.pid)
			} else {
				requireNoTickets(t, req.AdmissionRoot)
			}
			checkLeaks()
		})
	}
}

// Wherever the cancellation lands, an accepted supervisor runs on and a refused
// one is reaped.
func TestStartCancellationRace(t *testing.T) {
	t.Setenv(modeEnv, "accept")
	checkLeaks := bgtest.LeakCheck(t)
	seen := map[bool]int{}
	for _, delay := range []time.Duration{0, 100 * time.Microsecond, 500 * time.Microsecond,
		2 * time.Millisecond, 8 * time.Millisecond, 32 * time.Millisecond, time.Minute} {
		spawn, start := recordStart(t)
		ctx, cancel := context.WithCancel(context.Background())
		timer := time.AfterFunc(delay, cancel)
		accepted, err := starter{start: start}.run(ctx, testExe(t), tempRootsRequest(t))
		timer.Stop()
		cancel()
		seen[accepted != nil]++
		switch {
		case accepted != nil:
			if err != nil || accepted.Supervisor.PID != spawn.pid {
				t.Fatalf("after %v: accepted = %+v, %v, want supervisor %d", delay, accepted, err, spawn.pid)
			}
			requireCleanExit(t, spawn.pid)
		case !errors.Is(err, context.Canceled):
			t.Fatalf("after %v: error = %v, want the cancellation", delay, err)
		case spawn.pid != 0:
			requireGone(t, spawn.pid)
		}
	}
	if seen[true] == 0 || seen[false] == 0 {
		t.Errorf("accepted %d, refused %d, want both outcomes", seen[true], seen[false])
	}
	checkLeaks()
}

// A reply that is already there wins over a cancellation, because the run it
// accepts is already stored. The loop reaches both arms of the select.
func TestAwaitReplyPrefersAReadyReply(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan received, 1)
	for i := range 64 {
		done <- received{frame: []byte("reply")}
		if frame, err := awaitReply(ctx, done); err != nil || string(frame) != "reply" {
			t.Fatalf("round %d: awaitReply = %q, %v, want the reply", i, frame, err)
		}
	}
}

// The request is checked before the context, and both before any process.
func TestStartRefusesBeforeSpawning(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	injected := errors.New("injected start failure")
	huge := validStartRequest()
	huge.Tasks[0].Prompt = strings.Repeat("x", RequestLimit)
	encoded, err := encodeRequest(huge)
	if err != nil {
		t.Fatal(err)
	}
	invalid := validStartRequest()
	invalid.RunID = "bogus"
	for _, tc := range []struct {
		name  string
		ctx   context.Context
		req   Request
		spawn bool // the process starter is reached
		is    error
		want  []string
	}{
		{"cancelled", cancelled, validStartRequest(), false, context.Canceled, nil},
		{"invalid request", cancelled, invalid, false, nil, []string{"start supervisor handoff: encode supervisor start request: "}},
		{"request too large", cancelled, huge, false, ErrRequestTooLarge,
			[]string{fmt.Sprintf("encode to %d bytes", len(encoded)), "above the limit of 64 MiB", "split it across runs"}},
		{"the process cannot start", context.Background(), validStartRequest(), true, injected, []string{"start supervisor handoff: " + injected.Error()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			s := starter{start: func(string, roleproc.Role) (child, error) {
				calls++
				return nil, injected
			}}
			accepted, err := s.run(tc.ctx, "unused", tc.req)
			if accepted != nil || err == nil || (tc.is != nil && !errors.Is(err, tc.is)) {
				t.Fatalf("run = %v, %v, want a refusal (%v)", accepted, err, tc.is)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want %q", err, want)
				}
			}
			if (calls > 0) != tc.spawn {
				t.Errorf("process starts = %d, want reached = %v", calls, tc.spawn)
			}
		})
	}
}
