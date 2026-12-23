// Package history is the merged view of every run on disk, in all the layouts
// pi-worker has used, and the prune that deletes runs from it.
package history

import (
	"github.com/arasovic/pi-worker/internal/background"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// History reads and prunes the runs under two roots.
type History struct {
	// Records is the records directory: flat records and run directories.
	Records string
	// Legacy is where older versions kept background run directories.
	Legacy string
	// listRecords reads the flat records of a directory, listRunDirs its run
	// directories. Tests replace them to list what the readers never would.
	listRecords func(dir string) ([]runlog.Run, error)
	listRunDirs func(root string) ([]runlog.Run, error)
}

// New returns the history of the runs under records and legacy. It touches
// nothing.
func New(records, legacy string) *History {
	return &History{Records: records, Legacy: legacy, listRecords: runlog.List, listRunDirs: background.ListRuns}
}

// List returns one entry per run id, newest first. The slice is never nil and
// nothing is written.
func (h *History) List() ([]runlog.Run, error) {
	runs, _, err := h.listRunInventory(h.Records, h.Legacy)
	if err != nil {
		return nil, err
	}
	if runs == nil {
		runs = []runlog.Run{}
	}
	return runs, nil
}
