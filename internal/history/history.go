// Package history is the merged view of every run on disk, in all the layouts
// pi-worker has used, and the prune that deletes runs from it.
package history

import (
	"fmt"
	"slices"
	"strings"

	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// History reads and prunes the runs under two roots.
type History struct {
	// records is the records directory: flat records and run directories.
	records string
	// legacy is where older versions kept background run directories.
	legacy string
	// listRecords reads the flat records of a directory, listRunDirs its run
	// directories. Tests replace them to list what the readers never would.
	listRecords func(dir string) ([]runlog.Run, error)
	listRunDirs func(root string) ([]runlog.Run, error)
}

// New returns the history of the runs under records and legacy. It touches
// nothing.
func New(records, legacy string) *History {
	listRecords := func(dir string) ([]runlog.Run, error) { return runlog.NewReader(dir).List() }
	return &History{records: records, legacy: legacy, listRecords: listRecords, listRunDirs: snapshot.ListRuns}
}

// List returns one entry per run id, newest first. The slice is never nil and
// nothing is written.
func (h *History) List() ([]runlog.Run, error) {
	listed, err := h.inventory()
	if err != nil {
		return nil, err
	}
	return listed.runs, nil
}

// artifact is one place a run was found: a run directory or a flat record.
type artifact struct {
	runlog.Run
	dir bool
}

// inventory is what one listing found.
type inventory struct {
	// runs has one entry per run id, newest first.
	runs []runlog.Run
	// artifacts holds every place each id was found, each path once, run
	// directories first. Deleting a run removes all of them.
	artifacts map[string][]artifact
}

// inventory reads the three sources. An id found more than once is listed from
// the first of them in this order: the run directories in the records
// directory, whose snapshot status and wait read and which turns terminal
// before the record is finished; the legacy directories; the flat records.
func (h *History) inventory() (inventory, error) {
	records, err := h.listRecords(h.records)
	if err != nil {
		return inventory{}, fmt.Errorf("list runs: %w", err)
	}
	dirs, err := h.listRunDirs(h.records)
	if err != nil {
		return inventory{}, fmt.Errorf("list run directories: %w", err)
	}
	legacy, err := h.listRunDirs(h.legacy)
	if err != nil {
		return inventory{}, fmt.Errorf("list background runs: %w", err)
	}
	found := inventory{runs: []runlog.Run{}, artifacts: make(map[string][]artifact)}
	seenPath := make(map[string]bool)
	add := func(runs []runlog.Run, dir bool) {
		for _, run := range runs {
			if _, listed := found.artifacts[run.RunID]; !listed {
				found.runs = append(found.runs, run)
			}
			if !seenPath[run.Path] {
				seenPath[run.Path] = true
				found.artifacts[run.RunID] = append(found.artifacts[run.RunID], artifact{Run: run, dir: dir})
			}
		}
	}
	add(dirs, true)
	add(legacy, true)
	add(records, false)
	slices.SortFunc(found.runs, func(a, b runlog.Run) int { return strings.Compare(b.RunID, a.RunID) })
	return found, nil
}
