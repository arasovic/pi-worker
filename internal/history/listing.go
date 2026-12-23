package history

import (
	"fmt"
	"sort"

	"github.com/arasovic/pi-worker/internal/runlog"
)

// runArtifact is one place a run was found: a run directory — read by
// the background reader, either inside the records directory or in the
// legacy background root — or a flat .jsonl record in the records
// directory.
type runArtifact struct {
	runlog.Run
	dir bool
}

// listRunInventory is the one listing runs list shows and runs prune
// selects from: one entry per run id, newest first, plus every artifact
// each id was found under. Three readers feed it — the run directories
// inside the records directory, the legacy background root, and the
// flat records — and an id found more than once is listed once, from
// the first of them in that order: a run directory carries the snapshot
// runs status and wait read, it turns terminal before the record's
// finish line is written, and the newer layout wins over the legacy
// one. The artifacts map keeps every place an id was found, each path
// once, directories first, so a prune of the run removes all of them.
func (h *History) listRunInventory(dir, bgRoot string) ([]runlog.Run, map[string][]runArtifact, error) {
	flatRuns, err := h.listRecords(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("list runs: %w", err)
	}
	// The directory reader skips everything that is not a directory
	// named by a run id, so the flat records and reported.json inside
	// the records directory are not read twice.
	dirRuns, err := h.listRunDirs(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("list run directories: %w", err)
	}
	bgRuns, err := h.listRunDirs(bgRoot)
	if err != nil {
		return nil, nil, fmt.Errorf("list background runs: %w", err)
	}
	var runs []runlog.Run
	artifacts := make(map[string][]runArtifact)
	seenPath := make(map[string]bool)
	for _, source := range []struct {
		runs []runlog.Run
		dir  bool
	}{{dirRuns, true}, {bgRuns, true}, {flatRuns, false}} {
		for _, r := range source.runs {
			if _, listed := artifacts[r.RunID]; !listed {
				runs = append(runs, r)
			}
			if seenPath[r.Path] {
				continue
			}
			seenPath[r.Path] = true
			artifacts[r.RunID] = append(artifacts[r.RunID], runArtifact{Run: r, dir: source.dir})
		}
	}
	// Each reader returns its own entries newest first; the merged slice
	// is sorted again so the interleaving is chronological. Ids are
	// unique after the merge, so the order is total.
	sort.Slice(runs, func(i, j int) bool { return runs[i].RunID > runs[j].RunID })
	return runs, artifacts, nil
}
