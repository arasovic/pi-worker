package pi

import (
	"io"
	"strconv"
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
	// The budgets of the three lanes and one line for the exhaustion notice
	// add up to the bound of a run.
	debugRegularLineBudget   = 315
	debugHeartbeatLineBudget = 180
	debugTerminalLineBudget  = 16
	debugBudgetNoticeLines   = 1
	debugLineBudget          = debugRegularLineBudget + debugHeartbeatLineBudget + debugTerminalLineBudget + debugBudgetNoticeLines
)

// debugBudgetExhausted is written once, when a lane first runs out.
const debugBudgetExhausted = "debug budget exhausted"

// DebugSink writes the debug lines of one run. It is safe for concurrent use,
// strips control characters so that a hostile value cannot forge a line, and
// bounds the number and length of lines. A nil sink or writer does nothing.
// Worker hosts of a background run each have their own, so there the bound is
// per worker.
type DebugSink struct {
	mu                sync.Mutex
	w                 io.Writer
	start             time.Time
	now               func() time.Time
	newHeartbeatTimer func(time.Duration) debugTimer
	lines             int
	regularLines      int
	heartbeatLines    int
	terminalLines     int
	notified          bool
}

// NewDebugSink returns a sink on the wall clock.
func NewDebugSink(w io.Writer) *DebugSink {
	return newDebugSink(w, time.Now())
}

// NewDebugSinkAt counts elapsed time from start, so that the processes of one
// run share an origin.
func NewDebugSinkAt(w io.Writer, start time.Time) *DebugSink {
	return newDebugSink(w, start)
}

func newDebugSink(w io.Writer, start time.Time) *DebugSink {
	return newDebugSinkWithClock(w, start, time.Now)
}

// newDebugSinkWithClock lets a test drive the clock.
func newDebugSinkWithClock(w io.Writer, start time.Time, now func() time.Time) *DebugSink {
	return &DebugSink{
		w: w, start: start, now: now,
		newHeartbeatTimer: newStandardDebugTimer,
	}
}

// Worker returns the view of the sink for one worker.
func (s *DebugSink) Worker(id int) *WorkerScope {
	return &WorkerScope{sink: s, id: id, lastPhase: "starting"}
}

// Elapsed is the time since the sink's origin. It is nil-safe.
func (s *DebugSink) Elapsed() time.Duration {
	if s == nil || s.now == nil {
		return 0
	}
	return s.now().Sub(s.start)
}

// WorkerScope is one worker's view of a sink. It holds that worker's label and
// heartbeat state.
type WorkerScope struct {
	sink *DebugSink
	id   int

	heartbeatMu       sync.Mutex
	heartbeatRunning  bool
	heartbeatStop     func()
	heartbeatActivity chan<- struct{}
	lastActivity      time.Duration
	lastPhase         string
}

// Log writes one line in the regular lane. The fields must already be safe to
// show. A nil scope does nothing.
func (w *WorkerScope) Log(event string, fields ...string) {
	if w == nil || w.sink == nil {
		return
	}
	if phase, ok := fixedDebugPhase(event); ok {
		w.heartbeatMu.Lock()
		w.lastPhase = phase
		w.heartbeatMu.Unlock()
	}
	fields = append([]string{"worker=" + strconv.Itoa(w.id), event}, fields...)
	if w.sink.log(w, debugRegularLineKind, fields) {
		w.recordDebugActivity()
	}
}

// LogTerminal writes a settlement or final status line in its own lane, which
// regular and heartbeat lines cannot fill.
func (w *WorkerScope) LogTerminal(event string, fields ...string) {
	if w == nil || w.sink == nil {
		return
	}
	if phase, ok := fixedDebugPhase(event); ok {
		w.heartbeatMu.Lock()
		w.lastPhase = phase
		w.heartbeatMu.Unlock()
	}
	fields = append([]string{"worker=" + strconv.Itoa(w.id), event}, fields...)
	if w.sink.log(w, debugTerminalLineKind, fields) {
		w.recordDebugActivity()
	}
}

func fixedDebugPhase(event string) (string, bool) {
	switch event {
	case debugStarting:
		return "starting", true
	case debugThinking:
		return "thinking-confirmed", true
	case debugModelThinking:
		return "model-thinking", true
	case debugModelOutput:
		return "model-output", true
	case debugModelToolCall:
		return "model-tool-call", true
	case debugModelActivity:
		return "model-activity", true
	case debugContinuation:
		return "continuation", true
	case debugSettled:
		return "settled", true
	default:
		return "", false
	}
}

func (w *WorkerScope) recordDebugActivity() {
	if w == nil || w.sink == nil {
		return
	}
	w.heartbeatMu.Lock()
	w.lastActivity = w.Elapsed()
	activity := w.heartbeatActivity
	w.heartbeatMu.Unlock()
	if activity != nil {
		select {
		case activity <- struct{}{}:
		default:
		}
	}
}

func (s *DebugSink) logHeartbeat(scope *WorkerScope, fields ...string) bool {
	return s.log(scope, debugHeartbeatLineKind, append([]string{"worker=" + strconv.Itoa(scope.id)}, fields...))
}

// Elapsed is the run elapsed time on the shared sink clock. It is
// nil-safe.
func (w *WorkerScope) Elapsed() time.Duration {
	if w == nil {
		return 0
	}
	return w.sink.Elapsed()
}

// enabled reports whether this scope has a real destination. It lets callers
// avoid starting background diagnostics when debug output is disabled.
func (w *WorkerScope) enabled() bool {
	return w != nil && w.sink != nil && w.sink.w != nil
}

type debugLineKind uint8

const (
	debugRegularLineKind debugLineKind = iota
	debugHeartbeatLineKind
	debugTerminalLineKind
)

// log writes one sanitized line and reports whether a line was actually
// emitted. The report drives the worker activity signal, so suppressed lines
// never postpone a heartbeat.
func (s *DebugSink) log(scope *WorkerScope, kind debugLineKind, fields []string) bool {
	if s.w == nil {
		return false
	}
	line := "[pi-worker +" + s.elapsedString() + "] " + strings.Join(fields, " ")
	line = TruncateUTF8(sanitizeLine(line), debugMaxLineBytes)

	s.mu.Lock()
	defer s.mu.Unlock()

	if kind == debugTerminalLineKind {
		if s.terminalLines >= debugTerminalLineBudget || s.lines >= debugLineBudget {
			return false
		}
		s.terminalLines++
		s.lines++
		s.writeLocked(line)
		return true
	}

	laneLimit := debugRegularLineBudget
	laneLines := &s.regularLines
	if kind == debugHeartbeatLineKind {
		laneLimit = debugHeartbeatLineBudget
		laneLines = &s.heartbeatLines
	}
	if *laneLines >= laneLimit || s.lines >= debugLineBudget {
		if !s.notified && s.lines < debugLineBudget {
			s.notified = true
			s.lines++
			s.writeLocked("[pi-worker +" + s.elapsedString() + "] worker=" +
				strconv.Itoa(scope.id) + " " + debugBudgetExhausted)
			return true
		}
		return false
	}
	(*laneLines)++
	s.lines++
	s.writeLocked(line)
	return true
}

// writeLocked writes one complete line. Callers hold the sink mutex.
func (s *DebugSink) writeLocked(line string) {
	_, _ = io.WriteString(s.w, line+"\n")
}

// elapsedString is the human-readable elapsed time on the sink clock.
func (s *DebugSink) elapsedString() string {
	return s.Elapsed().Round(time.Millisecond).String()
}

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
