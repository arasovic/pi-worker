package history

import (
	"context"
	"fmt"
	"os"

	"github.com/arasovic/pi-worker/internal/runlog"
)

// Outcome is what a prune deleted and what it kept.
type Outcome struct {
	Deleted        []string
	KeptNewest     int
	KeptRunning    []string
	KeptUnreadable []string
}

// Fate is what Delete did with one run.
type Fate int

const (
	// Deleted means every place the run was found is gone.
	Deleted Fate = iota
	// Spared means a check at delete time kept the run.
	Spared
	// Failed means the run was refused or could not be removed.
	Failed
)

// Result is what Delete did with one run. Err is set when Fate is Failed.
type Result struct {
	RunID string
	Fate  Fate
	Err   error
}

// Plan is one prune. Call Pin before asking anyone to confirm, Refresh after
// the confirmation, then Delete, and Close in every case.
type Plan struct {
	// Runs lists the runs Delete removes, newest first.
	Runs []runlog.Run
	// Outcome holds what the plan keeps and, after Delete, what was deleted.
	Outcome Outcome

	history   *History
	keep      int
	selection pruneSelection
	roots     map[string]*os.Root
}

// Plan lists the runs and selects what a prune that keeps the newest keep runs
// deletes. It changes nothing.
func (h *History) Plan(keep int) (*Plan, error) {
	runs, artifacts, err := h.listRunInventory(h.Records, h.Legacy)
	if err != nil {
		return nil, err
	}
	selection := selectPruneRuns(runs, artifacts, keep)
	return &Plan{
		Runs: selection.toDelete,
		Outcome: Outcome{
			KeptNewest:     selection.keptNewest,
			KeptRunning:    selection.keptRunningIDs,
			KeptUnreadable: selection.keptUnreadableIDs,
		},
		history:   h,
		keep:      keep,
		selection: selection,
		roots:     make(map[string]*os.Root),
	}, nil
}

// Pin opens each directory a selected run was found in, once. Every delete goes
// through that handle by bare name, so a directory swapped after Pin, during a
// question or mid-delete, cannot redirect it. os.OpenRoot follows a symlinked
// records directory. A swap between Plan and Pin is not detected here: the
// deletes go to the files that have the listed names in the new directory.
func (p *Plan) Pin() error {
	for _, run := range p.Runs {
		for _, art := range p.selection.artifacts[run.RunID] {
			parent := pruneParent(p.history.Records, p.history.Legacy, art)
			if parent == "" || p.roots[parent] != nil {
				continue
			}
			root, err := os.OpenRoot(parent)
			if err != nil {
				return fmt.Errorf("open %s: %w", parent, err)
			}
			p.roots[parent] = root
		}
	}
	return nil
}

// Close releases the directories Pin opened.
func (p *Plan) Close() {
	for _, root := range p.roots {
		root.Close()
	}
}

// Refresh lists the runs again and reports whether a new plan would delete the
// same runs through the same paths. When it would, the kept lists take the new
// values. The files compared at delete time stay the ones seen by Plan.
func (p *Plan) Refresh(ctx context.Context) (same bool, err error) {
	runs, artifacts, err := p.history.listRunInventory(p.history.Records, p.history.Legacy)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		return false, err
	}
	fresh := selectPruneRuns(runs, artifacts, p.keep)
	if !pruneDeletionSelectionEqual(p.selection, fresh) {
		return false, nil
	}
	p.Outcome.KeptNewest = fresh.keptNewest
	p.Outcome.KeptRunning = fresh.keptRunningIDs
	p.Outcome.KeptUnreadable = fresh.keptUnreadableIDs
	return true, nil
}

// Delete removes the planned runs, oldest first, and reports each one. A failure
// does not stop the others. It stops before the next run when ctx ends.
func (p *Plan) Delete(ctx context.Context, report func(Result)) {
	for i := len(p.Runs) - 1; i >= 0; i-- {
		if ctx.Err() != nil {
			return
		}
		id := p.Runs[i].RunID
		spared, err := removePruneRun(p.roots, p.history.Records, p.history.Legacy, p.selection.artifacts[id], p.selection.listedFiles)
		switch {
		case err != nil:
			report(Result{RunID: id, Fate: Failed, Err: err})
		case spared == "running":
			p.Outcome.KeptRunning = append(p.Outcome.KeptRunning, id)
			report(Result{RunID: id, Fate: Spared})
		case spared != "":
			p.Outcome.KeptUnreadable = append(p.Outcome.KeptUnreadable, id)
			report(Result{RunID: id, Fate: Spared})
		default:
			p.Outcome.Deleted = append(p.Outcome.Deleted, id)
			report(Result{RunID: id, Fate: Deleted})
		}
	}
}
