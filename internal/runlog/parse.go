package runlog

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/arasovic/pi-worker/internal/run"
)

// recordFacts is the shared parse of one record file, answering
// everything the three readers ask of it: the process identity and
// the display fields from the start line, the completion facts from
// the finish line, and every worker and descendant line's process
// identity. List reads all of it; InspectRecord needs only the pid and
// the finished flag, and the readers must agree on those facts — the
// interrupted-run warning, the list, and the leftover report classify
// the same record the same way.
type recordFacts struct {
	// pid is the process that wrote the record, from the start line.
	pid int
	// createTime is that process's creation time from the same line,
	// the second half of the pid's identity. Zero means the line
	// carried no creation time: a lookup that failed at write time or
	// a record written before the field existed. Only a usable value
	// is ever compared — a non-positive one, absent, zero, or
	// negative, one inside the first second of the epoch, or one in
	// the future, is no real creation time and carries no identity to
	// compare.
	createTime int64
	// workers holds every worker line's process identity, in record
	// order: the pid each worker launched paired with its creation
	// time. A record can carry up to three worker lines, one per
	// worker goroutine, and the leftover reader needs each group
	// under the run — a leftover in the second worker's group must
	// still be found.
	workers []workerFacts
	// descendants holds every descendant line's process identity, in
	// record order: the pid a worker's recorded descendant ran as
	// paired with its creation time. The leftover reader reports one on
	// that exact pair alone, with no group or age test, so the identity
	// must be collected wherever it sits between the first and last
	// lines.
	descendants []workerFacts
	// startedAt, workspace, tasks, and models are the start line's
	// display fields, copied verbatim. models holds the distinct
	// models the tasks named, in task order.
	startedAt string
	workspace string
	tasks     int
	models    []string
	// finished reports whether the record carries its finish line: its
	// last non-empty line decodes with event "finish".
	finished bool
	// finishedAtMillis is the finish line's instant in milliseconds
	// since the Unix epoch, the ceiling the leftover reader places on
	// a settled run's members: a genuine survivor was started by the
	// run and so cannot have been created after the run ended. Zero
	// means the record offers no instant — it carries no finish line,
	// or its finishedAt is absent or unparseable — and the leftover
	// reader then keeps its floor-only behaviour. A record with no
	// finish line deliberately does not fall back to the file's
	// modification time: that is a decision, not an oversight.
	finishedAtMillis int64
	// hasResult reports whether the finish line carries a result; when
	// it does, resultOutcome is the result's outcome verbatim.
	hasResult     bool
	resultOutcome string
	// badLines counts the non-empty lines that are not JSON at all — a
	// torn last line among them. They are skipped, never fatal.
	badLines int
}

// parseRecord reads one record and answers everything the three
// readers ask of it. It is the shared parse underneath inspectRecord
// and Leftovers: List needs more than the interrupted-run scan does,
// and duplicating the read and the line walk would give the readers a
// second chance to disagree about one record. A record that cannot be
// read or parsed returns an error, which all callers treat as settled;
// that includes a start line that is not a start line or carries no
// usable pid.
//
// The classification facts — the start line's event, pid and
// creation time, the last line's finish event — are decoded exactly
// as the interrupted-run scan always decoded them, so the scan's
// answers cannot move. The display fields (started-at, workspace, task count) and the finish
// line's result are decoded separately and best-effort: a malformed
// display field must not change what the scan reports, and a record
// being written right now can end in a partial last line, which never
// makes a live run look interrupted — the start line decides the
// classification whenever it parses.
func parseRecord(path string) (recordFacts, error) {
	data, err := readRecordFile(path)
	if err != nil {
		return recordFacts{}, err
	}
	lines := strings.Split(string(data), "\n")
	first, last := -1, -1
	var workers []workerFacts
	var descendants []workerFacts
	badLines := 0
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !json.Valid([]byte(line)) {
			badLines++
		}
		if first == -1 {
			first = i
		}
		last = i
		// Every non-empty line is a potential worker or descendant
		// line, collected independently of the classification facts: a
		// record can carry up to three workers, and a worker or
		// descendant line between the first and the last must still be
		// collected, or a leftover in its group would be invisible.
		// Both kinds require a positive pid to name anything.
		var worker workerLine
		if err := json.Unmarshal([]byte(line), &worker); err == nil && worker.PID > 0 {
			switch worker.Event {
			case "worker":
				workers = append(workers, workerFacts{pid: worker.PID, createTime: worker.CreateTime})
			case "descendant":
				descendants = append(descendants, workerFacts{pid: worker.PID, createTime: worker.CreateTime})
			}
		}
	}
	if first == -1 {
		return recordFacts{}, errors.New("record has no lines")
	}
	var start struct {
		Event      string `json:"event"`
		PID        int    `json:"pid"`
		CreateTime int64  `json:"createTime"`
	}
	if err := json.Unmarshal([]byte(lines[first]), &start); err != nil || start.Event != "start" || start.PID <= 0 {
		return recordFacts{}, errors.New("record has no usable start line")
	}
	rec := recordFacts{pid: start.PID, createTime: start.CreateTime, workers: workers, descendants: descendants, models: []string{}, badLines: badLines}
	// The display fields are best-effort: a malformed one leaves them
	// zero without touching the classification, which is decided by the
	// minimal facts above.
	var display struct {
		StartedAt string            `json:"startedAt"`
		Workspace string            `json:"workspace"`
		Tasks     []json.RawMessage `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(lines[first]), &display); err == nil {
		rec.startedAt = display.StartedAt
		rec.workspace = display.Workspace
		rec.tasks = len(display.Tasks)
		rec.models = taskModels(display.Tasks)
	}
	var finish struct {
		Event      string `json:"event"`
		FinishedAt string `json:"finishedAt"`
	}
	if err := json.Unmarshal([]byte(lines[last]), &finish); err != nil || finish.Event != "finish" {
		// No finish line — including a torn last line that does not
		// decode — so the run was still in flight when it stopped
		// writing; the liveness seam decides running from interrupted.
		return rec, nil
	}
	rec.finished = true
	// The finish instant is parsed best-effort, and only to bound the
	// leftover reader's age test: an absent or malformed finishedAt
	// leaves the ceiling at zero, the floor-only class, never an
	// error and never a guess. time.RFC3339 accepts only a four-digit
	// year, so a successfully parsed value always fits comfortably in
	// the whole-second allowance the leftover reader adds.
	if at, err := time.Parse(time.RFC3339, finish.FinishedAt); err == nil {
		rec.finishedAtMillis = at.UnixMilli()
	}
	var lastLine struct {
		Result *run.Result `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[last]), &lastLine); err == nil && lastLine.Result != nil {
		rec.hasResult = true
		rec.resultOutcome = string(lastLine.Result.Outcome)
	}
	return rec, nil
}

// taskModels collects the models the start line's task elements
// named, in task order and without repeats. An element whose model is
// absent or empty contributes nothing. The result is never nil: a
// start line whose task array carries no usable model, or carries no
// task array at all, yields the empty slice, so an entry's models
// field serialises as [] and never null.
func taskModels(tasks []json.RawMessage) []string {
	models := []string{}
	seen := make(map[string]struct{}, len(tasks))
	for _, task := range tasks {
		var element struct {
			Model string `json:"model"`
		}
		if err := json.Unmarshal(task, &element); err != nil || element.Model == "" {
			continue
		}
		if _, dup := seen[element.Model]; dup {
			continue
		}
		seen[element.Model] = struct{}{}
		models = append(models, element.Model)
	}
	return models
}

// workerFacts is the process identity of one worker line of a record:
// the pid the worker launched paired with that process's creation
// time. The pair is the identity — a pid alone is reused, so it cannot
// name a process on its own — and the creation time doubles as the
// group's age floor: nothing older than the worker can be its leftover.
type workerFacts struct {
	pid        int
	createTime int64
}
