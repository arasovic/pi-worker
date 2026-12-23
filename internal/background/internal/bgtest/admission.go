package bgtest

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/arasovic/pi-worker/internal/durable"
)

// AdmissionState is the wire shape of the admission state.json, declared here so
// tests read the file without using admission's own decoder.
type AdmissionState struct {
	SchemaVersion int               `json:"schemaVersion"`
	NextSequence  int               `json:"nextSequence"`
	Tickets       []AdmissionTicket `json:"tickets"`
}

// AdmissionTicket is one ticket in AdmissionState.
type AdmissionTicket struct {
	ID              string `json:"id"`
	Sequence        int    `json:"sequence"`
	RunID           string `json:"runId"`
	WorkerID        int    `json:"workerId"`
	OwnerPID        int    `json:"ownerPid"`
	OwnerCreateTime int64  `json:"ownerCreateTime"`
	State           string `json:"state"`
}

// ReadAdmissionState reads <root>/state.json, which must hold exactly one
// document with no unknown field.
func ReadAdmissionState(t *testing.T, root string) AdmissionState {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "state.json"))
	if err != nil {
		t.Fatalf("read admission state.json: %v", err)
	}
	var state AdmissionState
	if err := durable.DecodeStrict(bytes.NewReader(data), &state); err != nil {
		t.Fatalf("decode admission state.json: %v", err)
	}
	return state
}
