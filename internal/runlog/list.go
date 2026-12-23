package runlog

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Run is the listed shape of one run record: the start line's display
// fields, the outcome, and the record's path. It is an inventory
// entry, not the record itself.
type Run struct {
	RunID     string   `json:"runId"`
	StartedAt string   `json:"startedAt"`
	Workspace string   `json:"workspace"`
	Tasks     int      `json:"tasks"`
	Models    []string `json:"models"`
	Outcome   string   `json:"outcome"`
	Path      string   `json:"path"`
}

// List returns one entry per run record in dir, newest first — run ids
// begin with a fixed-width UTC timestamp, so sorting the ids as plain
// strings descending is chronological; no time is parsed to sort.
//
// The outcome is decided by the same facts and the same liveness seam
// Interrupted uses, never a second answer to the same question:
//
//   - the run's own outcome, verbatim, when the finish line carries a
//     result;
//   - "error" when the finish line carries the error arm instead — the
//     writer guarantees exactly one of the two;
//   - "running" when there is no finish line and the start line's
//     process — its pid paired with the line's creation time, when
//     one is recorded — is still alive, a doubtful lookup counting
//     as alive, the same fail-safe direction as the interrupted-run
//     warning;
//   - "interrupted" when there is no finish line and that process is
//     no longer alive;
//   - "unknown" when the record has no start line that parses — the
//     record is still listed, with empty display fields, because this
//     is an inventory and hiding an entry it cannot read would be
//     worse than showing it with what the file name tells.
//
// A missing records directory is not an error: there are no records to
// list. Only *.jsonl files are records: reported.json, its .tmp-*
// stages, and any other file are skipped silently, exactly as the
// interrupted-run scan skips them. List never writes anything: it does
// not touch reported.json, does not advance any watermark, and prints
// no interrupted-run warning.
func List(dir string) ([]Run, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		// A missing records directory is not an error: there are no
		// records, hence no runs to list.
		if os.IsNotExist(err) {
			return []Run{}, nil
		}
		return nil, err
	}
	runs := make([]Run, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		// Only *.jsonl files are records; the marker file itself is
		// excluded by the same filter and must stay excluded.
		if entry.IsDir() || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		path := filepath.Join(dir, name)
		runID := strings.TrimSuffix(name, ".jsonl")
		rec, err := parseRecord(path)
		if err != nil {
			// An unknown record is still listed, carrying what the file
			// name alone tells: the run id and the path. The models
			// field is never null: an unreadable record names no model,
			// so it carries the empty slice.
			runs = append(runs, Run{RunID: runID, Models: []string{}, Outcome: "unknown", Path: path})
			continue
		}
		run := Run{
			RunID:     runID,
			StartedAt: rec.startedAt,
			Workspace: rec.workspace,
			Tasks:     rec.tasks,
			Models:    rec.models,
			Path:      path,
		}
		switch {
		case rec.finished && rec.hasResult:
			// The finish line carries the run's own result: its outcome
			// is copied verbatim, never mapped or renamed.
			run.Outcome = rec.resultOutcome
		case rec.finished:
			// A finish line without a result is the error arm: the run
			// returned an error instead of a result, the two being
			// mutually exclusive in the record format.
			run.Outcome = "error"
		default:
			// No finish line: the run is either still in progress or was
			// interrupted, decided by the same liveness question the
			// interrupted-run scan and the leftover reader ask, answered
			// by the shared recordProcessAlive helper. A doubtful case
			// counts as alive — a liveness error, a creation-time lookup
			// error, a record without a creation time — so doubtful
			// cases resolve toward a live run, never toward a wrong
			// accusation of interruption.
			if recordProcessAlive(rec.pid, rec.createTime) {
				run.Outcome = "running"
			} else {
				run.Outcome = "interrupted"
			}
		}
		runs = append(runs, run)
	}
	// Newest first: the fixed-width timestamp at the start of every run
	// id makes plain string order chronological.
	sort.Slice(runs, func(i, j int) bool { return runs[i].RunID > runs[j].RunID })
	return runs, nil
}
