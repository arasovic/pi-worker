package runlog

import "github.com/arasovic/pi-worker/internal/run"

// schemaVersion is the version of the record lines. It is independent of the
// version of the run result that the finish line carries.
const schemaVersion = 1

// The values of the event field of a record line.
const (
	eventStart      = "start"
	eventWorker     = "worker"
	eventDescendant = "descendant"
	eventFinish     = "finish"
)

// startLine is the first line of a record.
type startLine struct {
	SchemaVersion int                  `json:"schemaVersion"`
	Event         string               `json:"event"`
	RunID         string               `json:"runId"`
	StartedAt     string               `json:"startedAt"`
	Workspace     string               `json:"workspace"`
	PID           int                  `json:"pid"`
	Tasks         []run.TaskProjection `json:"tasks"`
	// CreateTime is the creation time of process PID in milliseconds since the
	// Unix epoch, compared for exact equality. It is omitted when the process
	// table could not tell, and by records older than the field.
	CreateTime int64 `json:"createTime,omitempty"`
}

// processLine names a process of a run that is in flight. It is the process a
// worker started or a descendant of it.
type processLine struct {
	SchemaVersion int    `json:"schemaVersion"`
	Event         string `json:"event"`
	RunID         string `json:"runId"`
	At            string `json:"at"`
	WorkerID      int    `json:"workerId"`
	PID           int    `json:"pid"`
	// CreateTime is as in startLine.
	CreateTime int64 `json:"createTime,omitempty"`
}

// finishLine is the last line of a record. It carries Result or Error, never
// both.
type finishLine struct {
	SchemaVersion int         `json:"schemaVersion"`
	Event         string      `json:"event"`
	RunID         string      `json:"runId"`
	FinishedAt    string      `json:"finishedAt"`
	Result        *run.Result `json:"result,omitempty"`
	Error         string      `json:"error,omitempty"`
}
