package runlog

import (
	"errors"
	"io/fs"
	"sort"
)

// Run is one run as a listing shows it.
type Run struct {
	RunID     string   `json:"runId"`
	StartedAt string   `json:"startedAt"`
	Workspace string   `json:"workspace"`
	Tasks     int      `json:"tasks"`
	Models    []string `json:"models"`
	Outcome   string   `json:"outcome"`
	Path      string   `json:"path"`
}

// The values of Run.Outcome that only a listing reports. A finished run that has
// a result keeps the outcome of that result.
const (
	OutcomeRunning     = "running"     // not finished, and its owner is alive
	OutcomeInterrupted = "interrupted" // not finished, and its owner is gone
	OutcomeError       = "error"       // the run returned an error, not a result
	OutcomeUnknown     = "unknown"     // the record cannot be read
)

// List returns the flat records, newest first. It does not list run directories.
// A record that cannot be read is listed with its id and path only, because an
// inventory must not hide it. A missing records directory holds no runs.
func (r Reader) List() ([]Run, error) {
	entries, err := r.entries()
	if errors.Is(err, fs.ErrNotExist) {
		return []Run{}, nil
	}
	if err != nil {
		return nil, err
	}
	runs := make([]Run, 0, len(entries))
	for _, e := range entries {
		if !e.file.IsDir() {
			runs = append(runs, r.describe(e))
		}
	}
	// A run id starts with a fixed-width UTC time, so string order is time order.
	sort.Slice(runs, func(i, j int) bool { return runs[i].RunID > runs[j].RunID })
	return runs, nil
}

func (r Reader) describe(e entry) Run {
	rec, err := r.readRecord(e.path)
	if err != nil {
		return Run{RunID: e.id, Models: []string{}, Outcome: OutcomeUnknown, Path: e.path}
	}
	listed := Run{
		RunID:     e.id,
		StartedAt: rec.startedAt,
		Workspace: rec.workspace,
		Tasks:     rec.tasks,
		Models:    rec.models,
		Path:      e.path,
	}
	switch {
	case rec.result != nil:
		listed.Outcome = string(rec.result.Outcome)
	case rec.finished:
		listed.Outcome = OutcomeError
	case r.state(e, false, rec.pid, rec.createTime) == runRunning:
		listed.Outcome = OutcomeRunning
	default:
		listed.Outcome = OutcomeInterrupted
	}
	return listed
}
