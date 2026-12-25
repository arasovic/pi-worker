// Package gitchange measures what a run did to a git workspace. Capture
// records the workspace before any worker starts, Settle records what one
// finished task left behind, and Report states the whole change.
//
// A workspace that cannot be measured is reported with a stated reason. Every
// git command in this package is read-only.
package gitchange

import (
	"context"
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

	before      *State // nil when no work tree was confirmed
	err         error  // why the capture could not finish
	startedDone bool   // the run's context was already done at capture

	// root and workspace are captured before the run, because a task can
	// remove or rename the directory the run started in. Every later
	// measurement starts from them, never from the run's directory.
	root      string // repository root, empty when no work tree was confirmed
	workspace string // the run's directory in git's own letter case
	trust     *trustInputs
	dirty     map[string]fileStamp // paths already dirty before the run
}

// taskClaim is what one task declared it writes and what it left there.
type taskClaim struct {
	paths   []string
	settled map[string]fileStamp // set by Settle, see watching
	err     error                // why Settle has no stamps
}

// Report is what the run did to the workspace.
type Report struct {
	Git     *StateChange // nil unless HEAD, the branch or the stash list moved
	Changes *Changes     // never nil
	Writes  *WriteCheck  // nil unless the run declared writes
}

// Capture records dir before any worker starts. claims holds the declared
// write paths of each task in task order, and is nil when the run declared
// none.
func Capture(ctx context.Context, dir string, claims [][]string) *Baseline {
	return capture(ctx, dir, claims, budget)
}

func capture(ctx context.Context, dir string, claims [][]string, limit time.Duration) *Baseline {
	b := &Baseline{limit: limit, workspace: dir}
	if claims != nil {
		b.tasks = make([]taskClaim, len(claims))
		for i, paths := range claims {
			b.tasks[i].paths = paths
		}
	}
	limited, cancel := b.limited(ctx)
	defer cancel()
	b.before, b.err = Inspect(limited, dir)
	// Read now. Later, a context that died during the run looks the same.
	b.startedDone = ctx.Err() != nil
	if b.err == nil && b.before != nil {
		b.err = b.captureRoot(limited, dir)
	}
	if b.err == nil && b.before != nil && b.before.Head != "" {
		b.err = b.captureFiles(limited)
	}
	return b
}

// captureRoot records the repository root and the run's directory in git's
// spelling. Both are read from git now, so a link or a rename of the directory
// later cannot change them.
func (b *Baseline) captureRoot(ctx context.Context, dir string) error {
	root, err := repoRoot(ctx, dir)
	if err != nil {
		return err
	}
	prefix, err := gitexec.Run(ctx, dir, "rev-parse", "--show-prefix")
	if err != nil {
		return err
	}
	b.root = root
	// Declared paths must be spelled like git's paths, even when dir differs
	// from them in letter case only.
	b.workspace = filepath.Join(root, strings.TrimSuffix(prefix, "\n"))
	return nil
}

// limited bounds one pass over the workspace. The git command that the limit
// cuts off reports the cause given here.
func (b *Baseline) limited(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeoutCause(ctx, b.limit, fmt.Errorf("measuring took longer than %v", b.limit))
}

// captureFiles records what the manifest pass needs and a worker could change.
func (b *Baseline) captureFiles(ctx context.Context) error {
	var err error
	if b.trust, err = snapshotTrust(ctx, b.root); err != nil {
		return err
	}
	b.dirty, err = snapshotDirtyStamps(ctx, b.root, b.before.Head)
	return err
}

// watching reports whether finished tasks are watched. With several tasks that
// all declared their paths, a file that moves after its task finished was
// written by a task that did not declare it.
func (b *Baseline) watching() bool {
	return len(b.tasks) > 1 && b.err == nil && b.before != nil && b.before.Head != ""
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
		// A task that never started has no settled stamps, so every dirty
		// path it claimed counts as moved.
		paths = append(paths, movedPaths(task.settled, b.claimedBy(i, stamps))...)
	}
	return paths, err
}

// claimedBy keeps the stamps of the paths that task declared it writes.
func (b *Baseline) claimedBy(task int, stamps map[string]fileStamp) map[string]fileStamp {
	declared := reanchor(b.root, b.workspace, b.tasks[task].paths)
	claimed := make(map[string]fileStamp, len(stamps))
	for path, stamp := range stamps {
		if pathDeclared(declared, path) {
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
	return snapshotDirtyStamps(ctx, b.root, b.before.Head)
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
		claims := make([][]string, len(b.tasks))
		for i, task := range b.tasks {
			claims[i] = task.paths
		}
		report.Writes = checkWrites(report.Changes, claims, b.workspace, strays)
	}
	return report
}

// stateChange is best effort. A failed second inspection reports nothing.
func (b *Baseline) stateChange() *StateChange {
	if b.before == nil || b.root == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), stateBudget)
	defer cancel()
	after, err := Inspect(ctx, b.root)
	if err != nil || after == nil {
		return nil
	}
	return diffState(b.before, after)
}

// changes returns the manifest, or the reason there is none.
func (b *Baseline) changes() *Changes {
	switch {
	case b.err != nil:
		return OmittedMeasurementFailed(b.err)
	case b.before == nil && b.startedDone:
		return &Changes{Omitted: reasonContextDone}
	case b.before == nil:
		return &Changes{Omitted: reasonWorkTreeUnconfirmed}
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
