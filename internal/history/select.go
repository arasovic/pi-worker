package history

import (
	"os"
	"slices"
	"time"

	"github.com/arasovic/pi-worker/internal/runlog"
)

// selection is what one prune deletes and what it keeps.
type selection struct {
	inventory
	// toDelete lists the runs to delete, newest first.
	toDelete []runlog.Run
	// listed is what each path of a run to delete held when it was chosen.
	// The delete compares the path against it. A path that could not be looked
	// up has no entry and is refused at the delete.
	listed map[string]os.FileInfo
	// kept is the outcome before anything is deleted.
	kept Outcome
}

// selectRuns keeps the newest keep runs whatever their state. Of the others it
// keeps, and reports apart, a run with a running artifact and a run with an
// unreadable artifact that may be in the middle of being written: a flat
// record can still read running after the snapshot of its run turned
// terminal. It selects the rest for deletion, stale unreadable ones included,
// because clearing those is what prune is for.
func selectRuns(found inventory, keep int) selection {
	chosen := selection{
		inventory: found,
		listed:    make(map[string]os.FileInfo),
		kept: Outcome{
			KeptNewest:     min(keep, len(found.runs)),
			KeptRunning:    []string{},
			KeptUnreadable: []string{},
		},
	}
	for _, run := range found.runs[chosen.kept.KeptNewest:] {
		artifacts := found.artifacts[run.RunID]
		switch {
		case slices.ContainsFunc(artifacts, func(a artifact) bool { return a.Outcome == runlog.OutcomeRunning }):
			chosen.kept.KeptRunning = append(chosen.kept.KeptRunning, run.RunID)
		case slices.ContainsFunc(artifacts, func(a artifact) bool { return a.Outcome == runlog.OutcomeUnknown && recentlyModified(a.Path) }):
			chosen.kept.KeptUnreadable = append(chosen.kept.KeptUnreadable, run.RunID)
		default:
			chosen.toDelete = append(chosen.toDelete, run)
			for _, a := range artifacts {
				if info, err := os.Lstat(a.Path); err == nil {
					chosen.listed[a.Path] = info
				}
			}
		}
	}
	return chosen
}

// sameDeletions reports whether a and b delete the same runs, in the same
// order, each through the same paths.
func sameDeletions(a, b selection) bool {
	return slices.EqualFunc(a.toDelete, b.toDelete, func(x, y runlog.Run) bool {
		return x.RunID == y.RunID && x.Path == y.Path &&
			slices.EqualFunc(a.artifacts[x.RunID], b.artifacts[y.RunID], func(x, y artifact) bool { return x.Path == y.Path })
	})
}

// fresh reports whether a modification time is within the grace window, in
// which a record or run directory that cannot be read may still be being
// written.
func fresh(info os.FileInfo) bool {
	return time.Since(info.ModTime()) <= runlog.UnknownGrace
}

// recentlyModified is fresh for the file at path, by the timestamp of a link
// itself and never of its target. A file that cannot be looked up counts as
// fresh: what cannot be examined is not deleted.
func recentlyModified(path string) bool {
	info, err := os.Lstat(path)
	return err != nil || fresh(info)
}
