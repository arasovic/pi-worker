package pi

import (
	"sync"
	"time"
)

// heartbeatInterval is the silence after which a heartbeat line is written.
const heartbeatInterval = 30 * time.Second

// startHeartbeat writes a line for every interval in which this worker wrote
// none, for as long as alive reports true. The returned function ends that and
// waits for it. A nil scope starts nothing.
func (w *WorkerScope) startHeartbeat(alive func() bool) (stop func()) {
	if w == nil {
		return func() {}
	}
	w.mu.Lock()
	w.lastLine = time.Now()
	w.mu.Unlock()
	stopping, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		wait := w.sink.heartbeatInterval
		for {
			select {
			case <-stopping:
				return
			case <-time.After(wait):
			}
			if !alive() {
				return
			}
			wait = w.beat()
		}
	}()
	return sync.OnceFunc(func() {
		close(stopping)
		<-done
	})
}

// beat writes a heartbeat line after a whole interval of silence. It returns how
// long to wait before looking again.
func (w *WorkerScope) beat() time.Duration {
	interval := w.sink.heartbeatInterval
	w.mu.Lock()
	defer w.mu.Unlock()
	silence := time.Since(w.lastLine)
	if silence < interval {
		return interval - silence
	}
	w.writeLocked(&w.sink.heartbeat, debugWaiting,
		"last-phase="+w.phase, "silence="+milliseconds(silence), "process=alive")
	return interval
}
