// Package gitchange measures what a run did to a git workspace. Capture
// records the workspace before any worker starts, Settle records what one
// finished task left behind, Compare finds what moved after that, and Report
// states the whole change.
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
	dir   string
	tasks []taskClaim // in task order, nil when the run declared no writes

	before      *State // nil when no work tree was confirmed
	err         error  // why the capture could not finish
	startedDone bool   // the run's context was already done at capture

	root      string // repository root, empty on an unborn HEAD
	workspace string // dir in git's own letter case
	trust     *trustInputs
	dirty     map[string]fileStamp // paths already dirty before the run
}

// taskClaim is what one task declared it writes and what it left there.
type taskClaim struct {
	paths   []string
	settled map[string]fileStamp // set by Settle, see watching
}

// Comparison is a Baseline whose tasks have all finished.
type Comparison struct {
	baseline *Baseline
	strays   []string // paths that moved after their task settled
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
	b := &Baseline{dir: dir, workspace: dir}
	if claims != nil {
		b.tasks = make([]taskClaim, len(claims))
		for i, paths := range claims {
			b.tasks[i].paths = paths
		}
	}
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	b.before, b.err = Inspect(limited, dir)
	// Read now. Later, a context that died during the run looks the same.
	b.startedDone = ctx.Err() != nil
	if b.err == nil && b.before != nil && b.before.Head != "" {
		b.err = b.captureFiles(limited)
	}
	return b
}

// captureFiles records what the manifest pass needs and a worker could change.
func (b *Baseline) captureFiles(ctx context.Context) error {
	root, err := repoRoot(ctx, b.dir)
	if err != nil {
		return err
	}
	b.root = root
	prefix, err := gitexec.Run(ctx, b.dir, "rev-parse", "--show-prefix")
	if err != nil {
		return fmt.Errorf("git rev-parse --show-prefix: %w", err)
	}
	// Declared paths must be spelled like git's paths, even when dir differs
	// from them in letter case only.
	b.workspace = filepath.Join(root, strings.TrimSuffix(prefix, "\n"))
	if b.trust, err = snapshotTrust(ctx, root); err != nil {
		return err
	}
	if b.before.Dirty {
		b.dirty, err = snapshotDirtyStamps(ctx, b.dir, b.before.Head)
	}
	return err
}

// watching reports whether Settle and Compare apply. With several tasks that
// all declared their paths, a file that moves after its task finished was
// written by a task that did not declare it.
func (b *Baseline) watching() bool {
	return len(b.tasks) > 1 && b.err == nil && b.before != nil && b.before.Head != ""
}

// Settle records what task left behind. Call it before the task gives up its
// place in the queue, so that a later task cannot write first. Calls for
// different tasks may run concurrently.
func (b *Baseline) Settle(task int) error {
	if !b.watching() {
		return nil
	}
	stamps, err := b.stampNow()
	if err != nil {
		return fmt.Errorf("settlement snapshot task %d: %w", task+1, err)
	}
	b.tasks[task].settled = b.claimedBy(task, stamps)
	return nil
}

// Compare finds every claimed path that moved after its task settled. Call it
// after the last task finished.
func (b *Baseline) Compare() (*Comparison, error) {
	c := &Comparison{baseline: b}
	if !b.watching() {
		return c, nil
	}
	stamps, err := b.stampNow()
	if err != nil {
		return nil, fmt.Errorf("final snapshot: %w", err)
	}
	// A task that never started has no settled stamps, so every dirty path
	// it claimed counts as moved.
	for i, task := range b.tasks {
		c.strays = append(c.strays, diffStamps(task.settled, b.claimedBy(i, stamps))...)
	}
	return c, nil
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
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	return snapshotDirtyStamps(ctx, b.dir, b.before.Head)
}

// Report measures the workspace as it is now. It uses its own time limits,
// because a run that was cancelled or timed out still has to be measured.
func (c *Comparison) Report() Report {
	b := c.baseline
	report := Report{Git: b.stateChange(), Changes: b.changes()}
	if b.tasks != nil {
		claims := make([][]string, len(b.tasks))
		for i, task := range b.tasks {
			claims[i] = task.paths
		}
		report.Writes = checkWrites(report.Changes, claims, b.workspace, c.strays)
	}
	return report
}

// stateChange is best effort. A failed second inspection reports nothing.
func (b *Baseline) stateChange() *StateChange {
	if b.before == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), stateBudget)
	defer cancel()
	after, err := Inspect(ctx, b.dir)
	if err != nil || after == nil {
		return nil
	}
	return diffState(b.before, after)
}

// changes returns the manifest, or the reason there is none.
func (b *Baseline) changes() *Changes {
	switch {
	case b.err != nil:
		return OmittedMeasurementFailed()
	case b.before != nil:
		ctx, cancel := context.WithTimeout(context.Background(), budget)
		defer cancel()
		return measureChanges(ctx, b.dir, b.before, b.dirty, b.trust)
	case b.startedDone:
		return &Changes{Omitted: reasonContextDone}
	default:
		return &Changes{Omitted: reasonWorkTreeUnconfirmed}
	}
}
