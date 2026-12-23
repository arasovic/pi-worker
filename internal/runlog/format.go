package runlog

import (
	"github.com/arasovic/pi-worker/internal/run"
)

// schemaVersion is the run-record document version. It is the record's
// own version, independent of the run result's schemaVersion: the two
// documents evolve separately.
const schemaVersion = 1

// startLine is the first line of a run record, written before the run
// starts. Tasks carries projections (no raw content) produced by
// run.ProjectTasks.
type startLine struct {
	SchemaVersion int                  `json:"schemaVersion"`
	Event         string               `json:"event"`
	RunID         string               `json:"runId"`
	StartedAt     string               `json:"startedAt"`
	Workspace     string               `json:"workspace"`
	PID           int                  `json:"pid"`
	Tasks         []run.TaskProjection `json:"tasks"`
	// CreateTime is the process creation time of the process that
	// wrote the start line — the pi-worker itself — in milliseconds
	// since the Unix epoch, exactly as gopsutil reports it, for exact
	// equality against a later Process.CreateTime. Absent when the
	// lookup failed at write time, which is also the shape of every
	// record written before this field existed.
	CreateTime int64 `json:"createTime,omitempty"`
}

// workerLine is the line of a run record written while the run is in
// flight, one per started worker, carrying the identity of the process
// that worker launched: the pid paired with the process's creation
// time, the pair being the identity — a pid alone is reused, so it
// cannot name a process on its own. The same struct carries a
// descendant line too: its Event is "descendant" and its pid names one
// process descended from the worker.
type workerLine struct {
	SchemaVersion int    `json:"schemaVersion"`
	Event         string `json:"event"`
	RunID         string `json:"runId"`
	At            string `json:"at"`
	WorkerID      int    `json:"workerId"`
	PID           int    `json:"pid"`
	// CreateTime is the process creation time in milliseconds since
	// the Unix epoch, exactly as gopsutil reports it, for exact
	// equality against a later Process.CreateTime. Absent when the
	// lookup failed at write time, which is also the shape of every
	// record written before this field existed.
	CreateTime int64 `json:"createTime,omitempty"`
}

// finishLine is the final line of a run record. Result and Error are
// mutually exclusive: the run returned exactly one of them.
type finishLine struct {
	SchemaVersion int         `json:"schemaVersion"`
	Event         string      `json:"event"`
	RunID         string      `json:"runId"`
	FinishedAt    string      `json:"finishedAt"`
	Result        *run.Result `json:"result,omitempty"`
	Error         string      `json:"error,omitempty"`
}
