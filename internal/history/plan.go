package history

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"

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
	history *History
	keep    int
	chosen  selection
	outcome Outcome
	// roots are the directories Pin opened, by path.
	roots map[string]*os.Root
}

// Plan lists the runs and selects what a prune that keeps the newest keep runs
// deletes. It changes nothing.
func (h *History) Plan(keep int) (*Plan, error) {
	found, err := h.inventory()
	if err != nil {
		return nil, err
	}
	chosen := selectRuns(found, keep)
	return &Plan{
		history: h,
		keep:    keep,
		chosen:  chosen,
		outcome: chosen.kept,
		roots:   make(map[string]*os.Root),
	}, nil
}

// Runs lists the runs Delete removes, newest first.
func (p *Plan) Runs() []runlog.Run { return p.chosen.toDelete }

// Outcome is what the plan keeps and, after Delete, what was deleted.
func (p *Plan) Outcome() Outcome { return p.outcome }

// Pin opens each directory a selected run was found in, once. Every delete goes
// through that handle by bare name, so a directory swapped after Pin, during a
// question or mid-delete, cannot redirect it. os.OpenRoot follows a symlinked
// records directory. A swap between Plan and Pin is not detected here: the
// identity checks of Delete refuse what the new directory holds.
func (p *Plan) Pin() error {
	for _, run := range p.chosen.toDelete {
		for _, a := range p.chosen.artifacts[run.RunID] {
			dir := p.history.parentOf(a)
			if dir == "" || p.roots[dir] != nil {
				continue
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				return fmt.Errorf("open %s: %w", dir, err)
			}
			p.roots[dir] = root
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
// values. Delete still compares each path with what Plan saw.
func (p *Plan) Refresh(ctx context.Context) (same bool, err error) {
	found, err := p.history.inventory()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		return false, err
	}
	again := selectRuns(found, p.keep)
	if !sameDeletions(p.chosen, again) {
		return false, nil
	}
	p.outcome = again.kept
	return true, nil
}

// Delete removes the planned runs, oldest first, and reports each one. A failure
// does not stop the others. It stops before the next run when ctx ends.
func (p *Plan) Delete(ctx context.Context, report func(Result)) {
	for _, run := range slices.Backward(p.chosen.toDelete) {
		if ctx.Err() != nil {
			return
		}
		id := run.RunID
		result := Result{RunID: id, Fate: Spared}
		spared, err := p.remove(id)
		switch {
		case err != nil:
			result.Fate, result.Err = Failed, err
		case spared == sparedRunning:
			p.outcome.KeptRunning = append(p.outcome.KeptRunning, id)
		case spared == sparedUnreadable:
			p.outcome.KeptUnreadable = append(p.outcome.KeptUnreadable, id)
		default:
			result.Fate = Deleted
			p.outcome.Deleted = append(p.outcome.Deleted, id)
		}
		report(result)
	}
}

// spared is why a check at delete time kept a run. It is empty when none did.
type spared string

const (
	sparedRunning    spared = "running"
	sparedUnreadable spared = "unreadable"
)

// remove deletes every artifact of one run, run directories first and the flat
// record last. The first one spared or refused stops the run there, so that a
// run directory in use keeps the run's record too.
func (p *Plan) remove(runID string) (spared, error) {
	for _, a := range p.chosen.artifacts[runID] {
		root := p.roots[p.history.parentOf(a)]
		if root == nil {
			return "", fmt.Errorf("refusing to delete %q: outside the records directory and the background directory", a.Path)
		}
		var kept spared
		var err error
		if a.dir {
			kept, err = removeRunDir(root, a.Run, p.chosen.listed[a.Path])
		} else {
			kept, err = removeRecord(root, p.history.records, a.Run, p.chosen.listed[a.Path])
		}
		if kept != "" || err != nil {
			return kept, err
		}
	}
	return "", nil
}

// parentOf names the directory whose opened root a is removed through: the
// records directory for a flat record, whose path removeRecord checks, and for
// a run directory the records or legacy directory it sits in. It is empty for
// a run directory anywhere else.
func (h *History) parentOf(a artifact) string {
	if !a.dir {
		return filepath.Clean(h.records)
	}
	parent := filepath.Dir(a.Path)
	if parent == filepath.Clean(h.records) || parent == filepath.Clean(h.legacy) {
		return parent
	}
	return ""
}
