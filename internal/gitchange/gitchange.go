// Package gitchange measures what a run did to a git workspace. Capture
// records the workspace before any worker starts, Settle records what one
// finished task left behind, and Report states the whole change.
//
// A workspace that cannot be measured is reported with a stated reason. Every
// git command in this package is read-only.
package gitchange

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/arasovic/pi-worker/internal/gitexec"
)

// budget limits one pass over the workspace. The manifest pass can start one
// git command for each untracked file.
const budget = 30 * time.Second

// stateBudget limits the inspection that follows the run.
const stateBudget = 5 * time.Second

// Baseline is the workspace as it was before the run, plus what each task left
// behind while other tasks could still be working.
type Baseline struct {
	limit time.Duration // for each pass, see limited
	tasks []taskClaim   // in task order, nil when the run declared no writes

	before      *State // nil when Inspect failed
	err         error  // why the capture could not finish
	startedDone bool   // the run's context was already done at capture

	root  string // repository root, empty when no work tree was confirmed
	trust *trustInputs
	dirty map[string]fileStamp // paths already dirty before the run, and marked ones
}

// taskClaim is what one task declared it writes and what it left there.
type taskClaim struct {
	paths   []string             // relative to the repository root
	settled map[string]fileStamp // nil until Settle, see watching
	err     error                // why Settle has no stamps
}

// Report is what the run did to the workspace.
type Report struct {
	Git     *StateChange // nil unless HEAD, the branch or the stash list moved
	Changes *Changes     // never nil
	Writes  *WriteCheck  // nil unless the run declared writes
}

// Capture records dir before any worker starts. claims holds the declared
// write paths of each task in task order, relative to dir, and is nil when the
// run declared none.
func Capture(ctx context.Context, dir string, claims [][]string) *Baseline {
	return capture(ctx, dir, claims, budget)
}

func capture(ctx context.Context, dir string, claims [][]string, limit time.Duration) *Baseline {
	b := &Baseline{limit: limit}
	if claims != nil {
		b.tasks = make([]taskClaim, len(claims))
	}
	limited, cancel := b.limited(ctx)
	defer cancel()
	b.before, b.err = Inspect(limited, dir)
	// Read now. Later, a context that died during the run looks the same.
	b.startedDone = ctx.Err() != nil
	if b.err == nil {
		b.err = b.captureFiles(limited, dir, claims)
	}
	return b
}

// limited bounds one pass over the workspace. The git command that the limit
// cuts off reports the cause given here.
func (b *Baseline) limited(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeoutCause(ctx, b.limit, fmt.Errorf("measuring took longer than %v", b.limit))
}

// captureFiles records what the manifest pass needs and a worker could change.
// Even dir can be gone after the run, so nothing later depends on it.
func (b *Baseline) captureFiles(ctx context.Context, dir string, claims [][]string) error {
	root, err := repoRoot(ctx, dir)
	if err != nil {
		return err
	}
	b.root = root
	prefix, err := gitexec.Run(ctx, dir, "rev-parse", "--show-prefix")
	if err != nil {
		return err
	}
	// This is git's own spelling, and dir can differ from it in letter case.
	prefix = strings.TrimSuffix(prefix, "\n")
	for i, paths := range claims {
		if paths, err = gitSpelling(ctx, dir, paths); err != nil {
			return err
		}
		for _, path := range paths {
			b.tasks[i].paths = append(b.tasks[i].paths, filepath.Join(prefix, path))
		}
	}
	if b.before.Head == "" {
		return nil // no commit to compare with
	}
	if b.trust, err = snapshotTrust(ctx, root); err != nil {
		return err
	}
	b.dirty, err = snapshotDirtyStamps(ctx, root, b.before.Head, b.trust.marked)
	return err
}

// watching reports whether finished tasks are watched. With several tasks that
// all declared their paths, a file that moves after its task finished was
// written by a task that did not declare it.
func (b *Baseline) watching() bool {
	return len(b.tasks) > 1 && b.err == nil && b.before.Head != ""
}

// Settle records what task left behind. Call it before the task gives up its
// place in the queue, so that a later task cannot write first. Calls for
// different tasks may run concurrently.
func (b *Baseline) Settle(task int) {
	if !b.watching() {
		return
	}
	claim := &b.tasks[task]
	stamps, err := b.stampNow()
	if err != nil {
		claim.err = err
		return
	}
	claim.settled = b.claimedBy(task, stamps)
}

// strays returns the claimed paths that moved after their task settled. With an
// error some tasks could not be compared, and the paths are those of the others.
func (b *Baseline) strays() (paths []string, err error) {
	if !b.watching() {
		return nil, nil
	}
	stamps, err := b.stampNow()
	if err != nil {
		return nil, err
	}
	for i, task := range b.tasks {
		if task.err != nil {
			err = task.err
			continue
		}
		if task.settled == nil { // never started, so it left what was there
			task.settled = b.claimedBy(i, b.dirty)
		}
		paths = append(paths, movedPaths(task.settled, b.claimedBy(i, stamps))...)
	}
	return paths, err
}

// claimedBy keeps the stamps of the paths that task declared it writes.
func (b *Baseline) claimedBy(task int, stamps map[string]fileStamp) map[string]fileStamp {
	claimed := make(map[string]fileStamp, len(stamps))
	for path, stamp := range stamps {
		if pathDeclared(b.tasks[task].paths, path) {
			claimed[path] = stamp
		}
	}
	return claimed
}

// stampNow stamps the dirty paths under its own limit, because a cancelled run
// still has to be measured.
func (b *Baseline) stampNow() (map[string]fileStamp, error) {
	ctx, cancel := b.limited(context.Background())
	defer cancel()
	if err := requireRoot(ctx, b.root); err != nil {
		return nil, err
	}
	return snapshotDirtyStamps(ctx, b.root, b.before.Head, b.trust.marked)
}

// Report measures the workspace as it is now. Call it after the last task
// finished. It uses its own time limits, because a run that was cancelled or
// timed out still has to be measured.
func (b *Baseline) Report() Report {
	strays, err := b.strays()
	report := Report{Git: b.stateChange()}
	if err != nil {
		report.Changes = OmittedMeasurementFailed(err)
	} else {
		report.Changes = b.changes()
	}
	if b.tasks != nil {
		var declared []string
		for _, task := range b.tasks {
			declared = append(declared, task.paths...)
		}
		report.Writes = checkWrites(report.Changes, declared, strays)
	}
	return report
}

// stateChange is best effort. A failed second inspection reports nothing.
func (b *Baseline) stateChange() *StateChange {
	if b.root == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), stateBudget)
	defer cancel()
	if requireRoot(ctx, b.root) != nil {
		return nil
	}
	after, err := Inspect(ctx, b.root)
	if err != nil {
		return nil
	}
	return diffState(b.before, after)
}

// changes returns the manifest, or the reason there is none.
func (b *Baseline) changes() *Changes {
	var noWorkTree *NoWorkTreeError
	switch {
	case b.startedDone:
		return &Changes{Omitted: reasonContextDone}
	case errors.As(b.err, &noWorkTree):
		return &Changes{Omitted: reasonWorkTreeUnconfirmed, Cause: b.err.Error()}
	case b.err != nil:
		return OmittedMeasurementFailed(b.err)
	case b.before.Head == "":
		return &Changes{Omitted: reasonUnbornHead}
	}
	ctx, cancel := b.limited(context.Background())
	defer cancel()
	changes, err := measureChanges(ctx, b.root, b.before.Head, b.dirty, b.trust)
	if err != nil {
		return OmittedMeasurementFailed(err)
	}
	return changes
}
