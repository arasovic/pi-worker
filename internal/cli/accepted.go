package cli

import (
	"github.com/arasovic/pi-worker/internal/background"
	"github.com/arasovic/pi-worker/internal/run"
)

// acceptedDocument is what "run --background --json" prints: the stored
// snapshot without the prompts, which the caller has just sent.
type acceptedDocument struct {
	background.Snapshot
	Workers []acceptedWorker `json:"workers"`
}

type acceptedWorker struct {
	background.WorkerSnapshot
	Task acceptedTask `json:"task"`
}

// acceptedTask hides two fields of the stored task. The nil fields here are
// shallower than the embedded ones, so they win and omitempty drops them.
type acceptedTask struct {
	run.TaskProjection
	Prompt          *struct{} `json:"prompt,omitempty"`
	PromptTruncated *struct{} `json:"promptTruncated,omitempty"`
}

func newAcceptedDocument(snap background.Snapshot) acceptedDocument {
	document := acceptedDocument{Snapshot: snap, Workers: make([]acceptedWorker, 0, len(snap.Workers))}
	for _, worker := range snap.Workers {
		document.Workers = append(document.Workers, acceptedWorker{
			WorkerSnapshot: worker,
			Task:           acceptedTask{TaskProjection: worker.Task},
		})
	}
	return document
}
