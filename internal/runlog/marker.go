package runlog

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"time"

	"github.com/arasovic/pi-worker/internal/durable"
)

// markerSchemaVersion is the version of the marker document.
const markerSchemaVersion = 1

// markerFileName is the marker of Interrupted in the records directory. It does
// not end in .jsonl, so it is never taken for a record.
const markerFileName = "reported.json"

// marker is the document that makes Interrupted return a run only once.
type marker struct {
	SchemaVersion int `json:"schemaVersion"`
	// Watermark is the run id up to which no run is looked at again.
	Watermark string `json:"watermark"`
	// Reported lists the returned runs above the watermark, which an older or
	// newer unsettled run keeps from moving.
	Reported []string `json:"reported,omitempty"`
}

// ledger is the marker while one scan updates it. The scan visits runs in id
// order.
type ledger struct {
	watermark string
	reported  map[string]bool
	held      bool // an unsettled run keeps the watermark where it is
	now       time.Time
}

// hold stops the watermark before an unsettled run.
func (l *ledger) hold() { l.held = true }

// pass moves the watermark to a run that needs no second look. It reports false
// when the watermark has to stay.
func (l *ledger) pass(id string) bool {
	if l.held || startedRecently(id, l.now) {
		return false
	}
	l.watermark = id
	return true
}

// report remembers a returned run, by the watermark where it can move.
func (l *ledger) report(id string) {
	if !l.pass(id) {
		l.reported[id] = true
	}
}

// startedRecently reports whether the time in a run id is within
// interruptedRecentWindow of now. A flat record may have any name.
func startedRecently(id string, now time.Time) bool {
	started, err := ParseRunID(id)
	return err == nil && now.Sub(started) < interruptedRecentWindow
}

// loadLedger reads the marker. A marker that is missing, unreadable or of
// another version counts as empty, so the scan starts at the beginning.
func (r Reader) loadLedger() *ledger {
	l := &ledger{reported: map[string]bool{}, now: r.now()}
	data, err := r.readFile(filepath.Join(r.dir, markerFileName))
	if err != nil {
		return l
	}
	var m marker
	if err := json.Unmarshal(data, &m); err != nil || m.SchemaVersion != markerSchemaVersion {
		return l
	}
	l.watermark = m.Watermark
	for _, id := range m.Reported {
		l.reported[id] = true
	}
	return l
}

// saveLedger replaces the marker. It does not sync the directory, because a
// marker lost to a power failure only repeats a warning.
func (r Reader) saveLedger(l *ledger) error {
	m := marker{SchemaVersion: markerSchemaVersion, Watermark: l.watermark}
	for id := range l.reported {
		if id > l.watermark {
			m.Reported = append(m.Reported, id)
		}
	}
	slices.Sort(m.Reported)
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := durable.ReplaceFile(filepath.Join(r.dir, markerFileName), append(data, '\n')); err != nil {
		// The warning states the cause alone, without the step.
		return errors.Unwrap(err)
	}
	return nil
}
