package runlog

import (
	"slices"
	"time"

	"github.com/arasovic/pi-worker/internal/pi"
)

// watched is a process whose descendants are recorded under workerID. A recorded
// descendant is watched too, so its children are still found after it is
// reparented.
type watched struct {
	process  pi.ProcessIdentity
	workerID int
}

// watchLocked adds a process to the sweep and starts the sweeper on first use.
// r.mu is held.
func (r *Recorder) watchLocked(process pi.ProcessIdentity, workerID int) {
	r.watched = append(r.watched, watched{process: process, workerID: workerID})
	if r.stop == nil {
		r.stop, r.done = make(chan struct{}), make(chan struct{})
		go r.sweep(r.stop, r.done)
	}
}

func (r *Recorder) sweep(stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(r.sweepEvery)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			r.sweepOnce()
		}
	}
}

// sweepOnce records the descendants not seen before. The process table is read
// without r.mu.
func (r *Recorder) sweepOnce() {
	r.mu.Lock()
	current := slices.Clone(r.watched)
	r.mu.Unlock()

	roots := make([]pi.ProcessIdentity, len(current))
	for i, root := range current {
		roots[i] = root.process
	}
	for i, found := range r.procs.Descendants(roots) {
		if i >= len(current) {
			break
		}
		for _, process := range found {
			r.recordDescendant(time.Now(), current[i].workerID, process)
		}
	}
}

// recordDescendant writes the line of a process once and watches it.
func (r *Recorder) recordDescendant(at time.Time, workerID int, process pi.ProcessIdentity) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped || r.recorded[process] {
		return
	}
	r.recorded[process] = true
	r.writeProcessLocked(eventDescendant, at, workerID, process)
	r.watched = append(r.watched, watched{process: process, workerID: workerID})
}

// stopSweeper returns once no sweep can record anything more.
func (r *Recorder) stopSweeper() {
	r.mu.Lock()
	r.stopped = true
	stop, done := r.stop, r.done
	r.mu.Unlock()
	// Waited for without r.mu, which the sweeper may need to finish its sweep.
	if stop != nil {
		close(stop)
		<-done
	}
}
