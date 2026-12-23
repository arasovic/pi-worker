package snapshot

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/arasovic/pi-worker/internal/runlog"
)

// ListRuns returns one entry per run directory under root, newest first, in
// the shape runlog.List produces. A missing root holds no runs. A snapshot
// that cannot be loaded is listed with outcome "unknown".
func ListRuns(root string) ([]runlog.Run, error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return []runlog.Run{}, nil
	}
	if err != nil {
		return nil, err
	}
	store, err := NewStore(root)
	if err != nil {
		return nil, err
	}
	runs := make([]runlog.Run, 0, len(entries))
	for _, entry := range entries {
		if _, err := runlog.ParseRunID(entry.Name()); err != nil || !entry.IsDir() {
			continue
		}
		runs = append(runs, store.listEntry(entry.Name()))
	}
	// Run ids start with a fixed-width UTC timestamp.
	slices.SortFunc(runs, func(a, b runlog.Run) int { return strings.Compare(b.RunID, a.RunID) })
	return runs, nil
}

func (s *Store) listEntry(runID string) runlog.Run {
	path := filepath.Join(s.root, runID)
	snap, err := s.Load(runID)
	if err != nil {
		return runlog.Run{RunID: runID, Models: []string{}, Outcome: runlog.OutcomeUnknown, Path: path}
	}
	return runlog.Run{
		RunID:     snap.RunID,
		StartedAt: snap.AcceptedAt.UTC().Format(time.RFC3339),
		Workspace: snap.Workspace,
		Tasks:     len(snap.Workers),
		Models:    models(snap.Workers),
		Outcome:   snap.listedOutcome(path),
		Path:      path,
	}
}

// listedOutcome is the stored outcome of a finished run. An unfinished one is
// "running" while its owner lives and "interrupted" afterwards.
func (s Snapshot) listedOutcome(runDir string) string {
	switch {
	case s.Terminal && s.Outcome != nil:
		return string(*s.Outcome)
	case runlog.OwnerAlive(runDir, s.Supervisor.PID, s.Supervisor.CreateTime):
		return runlog.OutcomeRunning
	default:
		return runlog.OutcomeInterrupted
	}
}

// models returns the distinct models of the workers in worker order. It is
// never nil, so the field serialises as [].
func models(workers []Worker) []string {
	models := []string{}
	for _, w := range workers {
		if w.Task.Model != "" && !slices.Contains(models, w.Task.Model) {
			models = append(models, w.Task.Model)
		}
	}
	return models
}
