package pi

import (
	"sync"
	"time"
)

// debugHeartbeatInterval is the silence after which a heartbeat line is written.
const debugHeartbeatInterval = 30 * time.Second

// debugTimer is the heartbeat's timer. Tests give the sink a factory for a
// timer they drive.
type debugTimer interface {
	C() <-chan time.Time
	Reset(time.Duration)
	Stop()
}

type standardDebugTimer struct{ timer *time.Timer }

func (t *standardDebugTimer) C() <-chan time.Time   { return t.timer.C }
func (t *standardDebugTimer) Reset(d time.Duration) { t.timer.Reset(d) }
func (t *standardDebugTimer) Stop()                 { t.timer.Stop() }

func newStandardDebugTimer(d time.Duration) debugTimer {
	return &standardDebugTimer{timer: time.NewTimer(d)}
}

// startHeartbeat starts the worker's one liveness clock and returns the
// function that stops it and waits for it. A disabled scope starts nothing.
func (w *WorkerScope) startHeartbeat(alive func() bool) func() {
	if !w.enabled() {
		return func() {}
	}
	timerFactory := w.sink.newHeartbeatTimer
	if timerFactory == nil {
		timerFactory = newStandardDebugTimer
	}
	timer := timerFactory(debugHeartbeatInterval)
	if timer == nil {
		return func() {}
	}

	w.heartbeatMu.Lock()
	defer w.heartbeatMu.Unlock()
	if w.heartbeatRunning {
		timer.Stop()
		return w.heartbeatStop
	}
	stopping := make(chan struct{})
	done := make(chan struct{})
	activity := make(chan struct{}, 1)
	w.heartbeatRunning = true
	w.heartbeatActivity = activity
	w.lastActivity = w.Elapsed()
	var once sync.Once
	w.heartbeatStop = func() {
		once.Do(func() {
			close(stopping)
			timer.Stop()
			<-done
			w.heartbeatMu.Lock()
			defer w.heartbeatMu.Unlock()
			w.heartbeatRunning = false
			w.heartbeatActivity = nil
			w.heartbeatStop = nil
		})
	}
	go func() {
		defer close(done)
		w.beat(timer, stopping, activity, alive)
	}()
	return w.heartbeatStop
}

// beat runs until it is stopped or the process is gone. Every visible line
// restarts the silence interval.
func (w *WorkerScope) beat(timer debugTimer, stopping, activity <-chan struct{}, alive func() bool) {
	defer timer.Stop()
	for {
		select {
		case <-stopping:
			return
		case <-activity:
			resetDebugTimer(timer, debugHeartbeatInterval)
		case <-timer.C():
			if alive != nil && !alive() {
				return
			}
			resetDebugTimer(timer, w.beatIfSilent())
		}
	}
}

// beatIfSilent writes a heartbeat line after a full interval of silence and
// returns how long to wait before looking again.
func (w *WorkerScope) beatIfSilent() time.Duration {
	elapsed := w.Elapsed()
	w.heartbeatMu.Lock()
	silence := elapsed - w.lastActivity
	phase := w.lastPhase
	w.heartbeatMu.Unlock()
	if silence < debugHeartbeatInterval {
		return debugHeartbeatInterval - silence
	}
	if phase == "" {
		phase = "starting"
	}
	// The line does not go through Log, which would wake the loop it comes from.
	if w.sink.logHeartbeat(w, "phase=waiting-for-pi", "last-phase="+phase,
		"silence="+silence.Round(time.Millisecond).String(), "process=alive") {
		w.heartbeatMu.Lock()
		w.lastActivity = elapsed
		w.heartbeatMu.Unlock()
	}
	return debugHeartbeatInterval
}

func resetDebugTimer(timer debugTimer, d time.Duration) {
	timer.Stop()
	select {
	case <-timer.C():
	default:
	}
	timer.Reset(d)
}
