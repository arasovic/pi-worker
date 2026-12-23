package pi

import (
	"bytes"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeClock is a clock tests advance by hand.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// drivenTimer fires when the test says so. Ticks are unbuffered, so a send
// succeeds only while a heartbeat loop waits.
type drivenTimer struct {
	ticks  chan time.Time
	resets chan time.Duration
}

func (t *drivenTimer) C() <-chan time.Time   { return t.ticks }
func (t *drivenTimer) Reset(d time.Duration) { t.resets <- d }
func (t *drivenTimer) Stop()                 {}

func (t *drivenTimer) running() bool {
	select {
	case t.ticks <- time.Time{}:
		return true
	default:
		return false
	}
}

func driveHeartbeat(sink *DebugSink) *drivenTimer {
	timer := &drivenTimer{ticks: make(chan time.Time), resets: make(chan time.Duration, 64)}
	sink.newHeartbeatTimer = func(time.Duration) debugTimer { return timer }
	return timer
}

func TestHeartbeatReportsSilenceUntilStopped(t *testing.T) {
	clock := &fakeClock{t: time.Unix(0, 0)}
	var out bytes.Buffer
	sink := newDebugSinkWithClock(&out, clock.t, clock.now)
	timer := driveHeartbeat(sink)
	scope := sink.Worker(1)
	var dead atomic.Bool
	stop := scope.startHeartbeat(func() bool { return !dead.Load() })

	// rearm waits for the loop to set its timer again, after any line.
	rearm := func() time.Duration {
		t.Helper()
		select {
		case d := <-timer.resets:
			return d
		case <-time.After(time.Second):
			t.Fatal("the heartbeat did not reset its timer")
			return 0
		}
	}
	tick := func(after time.Duration) time.Duration {
		t.Helper()
		clock.advance(after)
		timer.ticks <- clock.now()
		return rearm()
	}
	expect := func(phase string) {
		t.Helper()
		bodies := debugBodies(t, out.String())
		want := "worker=1 phase=waiting-for-pi last-phase=" + phase + " silence=30s process=alive"
		if got := bodies[len(bodies)-1]; got != want {
			t.Errorf("heartbeat = %q, want %q", got, want)
		}
	}

	// An early tick stays silent and waits only for the rest of the interval.
	if d := tick(10 * time.Second); d != 20*time.Second || out.Len() != 0 {
		t.Errorf("early tick re-armed %v and wrote %q, want 20s and nothing", d, out.String())
	}
	tick(20 * time.Second)
	expect("starting")
	tick(debugHeartbeatInterval)
	expect("starting")

	// A visible line restarts the interval.
	clock.advance(5 * time.Second)
	scope.Log(debugModelThinking, "elapsed=65s")
	if d := rearm(); d != debugHeartbeatInterval {
		t.Errorf("a visible line re-armed %v, want %v", d, debugHeartbeatInterval)
	}
	tick(debugHeartbeatInterval)
	expect("model-thinking")

	stop()
	stop()
	if timer.running() {
		t.Error("the loop outlived stop")
	}

	// A process that is gone ends its heartbeat without a line.
	dead.Store(true)
	before := out.Len()
	stop = scope.startHeartbeat(func() bool { return !dead.Load() })
	clock.advance(debugHeartbeatInterval)
	timer.ticks <- clock.now()
	stop()
	if out.Len() != before {
		t.Errorf("a dead process was reported: %q", out.String()[before:])
	}
}
