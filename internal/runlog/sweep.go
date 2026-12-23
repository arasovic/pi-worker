package runlog

import (
	"time"

	"github.com/arasovic/pi-worker/internal/pi"
)

// liveDescendants is the private dependency-injection seam behind the
// descendant sweeper: it returns, for each given root identity, the
// identities of that root's live descendants from one process-table
// snapshot. Tests replace it with a scripted answer so the records they
// write stay hermetic; production never does.
var liveDescendants = pi.LiveDescendants

// descendantSweepInterval is how often the recorder looks up each
// recorded worker's descendant processes while the run is alive. One
// lookup of the whole tree costs a few milliseconds, so about once a
// second is cheap; a shorter interval records descendants sooner.
//
// ponytail: a process started and orphaned within one interval is
// missed; shorten the interval or hook process creation if that
// matters.
var descendantSweepInterval = time.Second

// sweepRoot is one process the sweeper watches: a worker root or a
// descendant already recorded under a worker. The worker id travels
// with the identity so a descendant's own later descendants are still
// attributed to the same worker after the descendant is reparented to
// init.
type sweepRoot struct {
	identity pi.ProcessIdentity
	workerID int
}

// addRootLocked appends one root and starts the recorder's single
// sweeper on first use. It must be called with r.mu held.
func (r *Recorder) addRootLocked(identity pi.ProcessIdentity, workerID int) {
	r.roots = append(r.roots, sweepRoot{identity: identity, workerID: workerID})
	if r.started {
		return
	}
	r.started = true
	r.stop = make(chan struct{})
	r.done = make(chan struct{})
	// The seams are read here, in the caller's goroutine, and handed to
	// the sweeper as private values: a sweeper that outlives its
	// Recorder must never read `liveDescendants` or
	// `descendantSweepInterval` while a test replaces them.
	interval := descendantSweepInterval
	lookup := liveDescendants
	go r.sweep(interval, lookup)
}

// sweep is the recorder's single descendant sweeper: on every tick it
// looks up the descendants of every root, records each identity it has
// not recorded yet, and promotes it to a root so its own later
// descendants are found even after it is reparented to init. The
// process-table read and the line write happen with mu released.
func (r *Recorder) sweep(interval time.Duration, lookup func([]pi.ProcessIdentity) [][]pi.ProcessIdentity) {
	defer close(r.done)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-r.stop:
			return
		case <-ticker.C:
			r.sweepOnce(lookup)
		}
	}
}

// sweepOnce performs one lookup over a snapshot of the roots. The
// snapshot is copied under mu and released before the process table is
// read; each new identity is then re-checked and marked under mu, and
// the descendant line is written after mu is released, because
// Descendant takes mu itself.
func (r *Recorder) sweepOnce(lookup func([]pi.ProcessIdentity) [][]pi.ProcessIdentity) {
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return
	}
	roots := make([]sweepRoot, len(r.roots))
	copy(roots, r.roots)
	r.mu.Unlock()

	found := lookup(rootIdentities(roots))
	if found == nil {
		return
	}
	for i, identities := range found {
		if i >= len(roots) {
			break
		}
		workerID := roots[i].workerID
		for _, identity := range identities {
			r.mu.Lock()
			if r.stopped {
				r.mu.Unlock()
				return
			}
			if r.recorded[identity] {
				r.mu.Unlock()
				continue
			}
			r.recorded[identity] = true
			r.roots = append(r.roots, sweepRoot{identity: identity, workerID: workerID})
			r.mu.Unlock()
			r.Descendant(time.Now(), workerID, identity.PID, identity.CreateTime)
		}
	}
}

// rootIdentities projects a root snapshot to the identities the lookup
// seam takes.
func rootIdentities(roots []sweepRoot) []pi.ProcessIdentity {
	identities := make([]pi.ProcessIdentity, len(roots))
	for i, root := range roots {
		identities[i] = root.identity
	}
	return identities
}
