package runlog

import (
	"encoding/json"
	"errors"
	"path/filepath"

	"github.com/arasovic/pi-worker/internal/durable"
)

// markerSchemaVersion is the reported-marker document version. Every
// document in this package versions itself independently — the record
// keeps its own schemaVersion — and the marker does the same.
const markerSchemaVersion = 1

// markerFileName is the one small file the interrupted-run reader keeps
// inside the records directory: how far it has already looked, so an
// interrupted run is warned about exactly once across runs. It is
// deliberately not a record: only *.jsonl files are records, so a
// reported.json can never collide with one.
const markerFileName = "reported.json"

// marker is the one-shot marker document. Watermark holds a run id —
// the record file name without .jsonl; ids sort chronologically as
// plain strings because a run id starts with a fixed-width UTC
// timestamp — and is how far the reader has already looked. Reported
// holds the run ids the reader reported although the watermark could
// not pass them, because an older run still in flight holds it back.
type marker struct {
	SchemaVersion int      `json:"schemaVersion"`
	Watermark     string   `json:"watermark"`
	Reported      []string `json:"reported,omitempty"`
}

// loadMarker reads the marker document through the same guarded open
// as the records: readRecordFile refuses anything that is not a
// regular file and anything above the size ceiling without blocking
// on a named pipe. A missing file, an unreadable one, and a document
// whose schemaVersion is not markerSchemaVersion all report absent:
// the caller scans everything.
func loadMarker(dir string) (marker, bool) {
	data, err := readRecordFile(filepath.Join(dir, markerFileName))
	if err != nil {
		return marker{}, false
	}
	var m marker
	if err := json.Unmarshal(data, &m); err != nil || m.SchemaVersion != markerSchemaVersion {
		return marker{}, false
	}
	return m, true
}

// writeMarker replaces the marker document in dir. A reader in flight never
// sees a half-written marker, so a lost concurrent write costs at most one
// duplicate warning. The directory is not synced: a marker lost to a power
// failure also costs only a repeated warning.
func writeMarker(dir string, m marker) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := durable.ReplaceFile(filepath.Join(dir, markerFileName), data); err != nil {
		// The warning states the cause alone, without the step.
		return errors.Unwrap(err)
	}
	return nil
}
