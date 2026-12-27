package supervisor

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// liveRun is the only writer of a run's snapshot while the run is in progress.
// Workers report from their own goroutines. durable changes only after a
// successful Replace, so it always matches the file.
type liveRun struct {
	store    *snapshot.Store
	identify identifyFunc
	clock    clock

	mu           sync.Mutex
	durable      snapshot.Snapshot
	launched     map[int]snapshot.Launch // by worker id
	unidentified []error                 // launches with no process identity
	unstored     []error                 // running snapshots that were not stored
}

func newLiveRun(store *snapshot.Store, accepted snapshot.Snapshot, identify identifyFunc) *liveRun {
	return &liveRun{
		store:    store,
		identify: identify,
		clock:    clock{latest: accepted.UpdatedAt},
		durable:  accepted,
		launched: make(map[int]snapshot.Launch),
	}
}

// clock gives the times of a snapshot, which cannot be stored when they are out
// of order. While the system clock is behind the latest time, because somebody
// set it back, this clock stands still.
type clock struct {
	mu     sync.Mutex
	latest time.Time
}

func (c *clock) now() time.Time {
	// Round drops the monotonic reading, which does not go back with the clock.
	now := time.Now().UTC().Round(0)
	c.mu.Lock()
	defer c.mu.Unlock()
	if now.After(c.latest) {
		c.latest = now
	}
	return c.latest
}

// processStarted records a launch and stores the worker as running. It is a
// pi.ProcessObserver, so pid is alive now, the only time its identity can be
// read.
func (r *liveRun) processStarted(workerID, pid int) {
	// Read before taking mu, so that another launch cannot delay it.
	startedAt := r.clock.now()
	process, err := r.identify(pid)

	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		// The worker stays queued in the snapshot.
		r.unidentified = append(r.unidentified, fmt.Errorf("observe worker %d launch: %w", workerID, err))
		return
	}
	launch := snapshot.Launch{Process: process, StartedAt: startedAt}
	r.launched[workerID] = launch
	running := r.durable.WorkerStarted(workerID, launch)
	if err := r.store.Replace(running); err != nil {
		r.unstored = append(r.unstored, fmt.Errorf("persist running snapshot for worker %d: %w", workerID, err))
		return
	}
	r.durable = running
}

// activity stores what a running worker reports. A report that cannot be stored
// is dropped: the next one carries the news, and it must not fail the run.
func (r *liveRun) activity(workerID int, activity pi.Activity) {
	r.mu.Lock()
	defer r.mu.Unlock()
	next, running := r.durable.WorkerReported(workerID, activity, r.clock.now())
	if running && r.store.Replace(next) == nil {
		r.durable = next
	}
}

func (r *liveRun) current() snapshot.Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.durable
}

func (r *liveRun) launches() map[int]snapshot.Launch {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.launched)
}

func (r *liveRun) identityFailures() []error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.unidentified)
}

func (r *liveRun) persistFailures() []error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.unstored)
}

// settle stores the terminal snapshot and then writes the last line of the
// record, in that order.
func (r *liveRun) settle(end snapshot.Ending, record *runlog.Recorder) error {
	runID := r.current().RunID
	terminal, err := r.current().Finished(end)
	if err != nil {
		err = fmt.Errorf("run accepted run (%s): build terminal snapshot: %w", runID, err)
		return r.giveUp(joinErrors(end.Err, err), err, record)
	}
	err = r.store.Replace(terminal)
	var tooLarge *snapshot.TooLargeError
	if errors.As(err, &tooLarge) {
		// Without the answer texts it fits, and the run stays readable.
		terminal = terminal.WithoutAnswers(tooLarge)
		if err = r.store.Replace(terminal); err != nil {
			return r.giveUp(tooLarge, fmt.Errorf("run accepted run (%s): replace terminal snapshot: %w", runID, err), record)
		}
	}
	// The record finishes even when the snapshot could not be stored, so the
	// two can disagree.
	_ = record.Finish(time.Now(), terminal.Result, nil)
	if err != nil {
		return fmt.Errorf("run accepted run (%s): replace terminal snapshot: %w", runID, err)
	}
	return nil
}

// giveUp stores the run as failed by cause when its result cannot be stored. It
// returns reported, joined with any failure to do that.
func (r *liveRun) giveUp(cause, reported error, record *runlog.Recorder) error {
	writeErr := r.storeFailed(cause)
	_ = record.Finish(time.Now(), nil, cause)
	return joinErrors(reported, writeErr)
}

// storeFailed stores a terminal snapshot that reports every unfinished worker as
// failed by cause.
func (r *liveRun) storeFailed(cause error) error {
	running := r.current()
	terminal, err := running.Abandoned(cause, r.launches(), r.clock.now())
	if err != nil {
		return fmt.Errorf("run accepted run (%s): build failed terminal snapshot: %w", running.RunID, err)
	}
	if err := r.store.Replace(terminal); err != nil {
		return fmt.Errorf("run accepted run (%s): replace failed terminal snapshot: %w", running.RunID, err)
	}
	return nil
}
