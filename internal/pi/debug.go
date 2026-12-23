package pi

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode"
)

// The debug events a worker may emit, each with the key=value fields listed
// beside it. A line reads "[pi-worker +<elapsed>] worker=<n> <event> ...".
const (
	debugStarting      = "phase=starting" // + provider= model= thinking-requested=
	debugThinking      = "phase=thinking-confirmed"
	debugModelThinking = "phase=model-thinking"  // + elapsed=
	debugModelOutput   = "phase=model-output"    // + elapsed=
	debugModelToolCall = "phase=model-tool-call" // + elapsed=
	debugModelActivity = "phase=model-activity"  // + elapsed=
	debugWaiting       = "phase=waiting-for-pi"  // + last-phase= silence= process=alive
	debugContinuation  = "phase=continuation"    // + attempt=
	debugSettled       = "phase=settled"
	debugStarted       = "status=started"
	debugCompleted     = "status=completed"
	debugFailed        = "status=failed"
)

const (
	// debugMaxLineBytes bounds a line, cut on a UTF-8 boundary.
	debugMaxLineBytes = 512
	// Each lane has a budget of its own, so that a flood in one leaves room in
	// the others. With the one exhaustion notice a sink writes at most 512 lines.
	debugRegularLineBudget   = 315
	debugHeartbeatLineBudget = 180
	debugTerminalLineBudget  = 16
)

// debugBudgetExhausted is written once, when a lane first runs out.
const debugBudgetExhausted = "debug budget exhausted"

// DebugSink writes the debug lines of one run. It is safe for concurrent use,
// strips control characters so that a hostile value cannot forge a line, and
// bounds the number and length of lines. A nil sink writes nothing. Worker hosts
// of a background run each have their own, so there the bound is per worker.
type DebugSink struct {
	start             time.Time
	heartbeatInterval time.Duration // shortened by a test

	mu        sync.Mutex
	w         io.Writer
	regular   debugLane
	heartbeat debugLane
	terminal  debugLane
	notified  bool
}

// debugLane counts the lines of one kind against their budget.
type debugLane struct{ lines, budget int }

// NewDebugSink returns a sink that counts elapsed time from now.
func NewDebugSink(w io.Writer) *DebugSink {
	return NewDebugSinkAt(w, time.Now())
}

// NewDebugSinkAt counts elapsed time from start, so that the processes of one
// run share an origin.
func NewDebugSinkAt(w io.Writer, start time.Time) *DebugSink {
	return &DebugSink{
		start:             start,
		heartbeatInterval: heartbeatInterval,
		w:                 w,
		regular:           debugLane{budget: debugRegularLineBudget},
		heartbeat:         debugLane{budget: debugHeartbeatLineBudget},
		terminal:          debugLane{budget: debugTerminalLineBudget},
	}
}

// Worker returns the view of the sink for one worker, nil for a nil sink.
func (s *DebugSink) Worker(id int) *WorkerScope {
	if s == nil {
		return nil
	}
	return &WorkerScope{sink: s, id: id, phase: "starting"}
}

// write writes one line and reports whether lane had room for it. The first line
// that a full regular or heartbeat lane drops is replaced by a notice.
func (s *DebugSink) write(lane *debugLane, workerID int, fields []string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case lane.lines < lane.budget:
		lane.lines++
	case lane != &s.terminal && !s.notified:
		s.notified = true
		fields = []string{debugBudgetExhausted}
	default:
		return false
	}
	line := fmt.Sprintf("[pi-worker +%s] worker=%d %s", milliseconds(time.Since(s.start)), workerID, strings.Join(fields, " "))
	_, _ = io.WriteString(s.w, TruncateUTF8(sanitizeLine(line), debugMaxLineBytes)+"\n")
	return true
}

// WorkerScope is one worker's view of a sink. A nil scope does nothing.
type WorkerScope struct {
	sink *DebugSink
	id   int

	mu       sync.Mutex // taken before the sink's
	phase    string     // the last phase logged
	lastLine time.Time  // when this worker last wrote a line
}

// Log writes one line in the regular lane. The fields must already be safe to
// show.
func (w *WorkerScope) Log(event string, fields ...string) {
	if w != nil {
		w.log(&w.sink.regular, event, fields)
	}
}

// logTerminal writes a settlement or final status line in its own lane, which
// regular and heartbeat lines cannot fill.
func (w *WorkerScope) logTerminal(event string, fields ...string) {
	if w != nil {
		w.log(&w.sink.terminal, event, fields)
	}
}

func (w *WorkerScope) log(lane *debugLane, event string, fields []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if phase, ok := strings.CutPrefix(event, "phase="); ok {
		w.phase = phase
	}
	w.writeLocked(lane, append([]string{event}, fields...)...)
}

// writeLocked writes a line and remembers when. The caller holds w.mu.
func (w *WorkerScope) writeLocked(lane *debugLane, fields ...string) {
	if w.sink.write(lane, w.id, fields) {
		w.lastLine = time.Now()
	}
}

// elapsed is the time since the sink's origin as a debug field value.
func (w *WorkerScope) elapsed() string {
	if w == nil {
		return ""
	}
	return milliseconds(time.Since(w.sink.start))
}

// milliseconds writes d the way every debug line does.
func milliseconds(d time.Duration) string { return d.Round(time.Millisecond).String() }

// sanitizeLine replaces every control character with '?' so a hostile event
// type, tool name, or other metadata value cannot forge a new log line.
func sanitizeLine(line string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, line)
}
