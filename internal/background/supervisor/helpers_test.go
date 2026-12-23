package supervisor

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/worktree"
)

// validStartRequest has every field set: two tasks with declared writes, binary
// data, a verify command and a worktree.
func validStartRequest() Request {
	return Request{
		RunID:      "20250102T101112Z-4242",
		AcceptedAt: time.Date(2025, 1, 2, 10, 11, 12, 0, time.UTC),
		Workspace:  "ws",
		Tasks: []run.Task{
			{
				Prompt:        "first task",
				Model:         "acme/m-1",
				ThinkingLevel: pi.ThinkingMedium,
				Writes:        run.WriteDeclaration{Declared: true, Paths: []string{"a.txt"}},
				Data: []run.DataFile{
					{Path: "in/one.bin", Content: []byte{0x00, 0x01, 0xff, 0xfe}},
					{Path: "in/two.bin", Content: []byte{0xde, 0xad, 0xbe, 0xef}},
				},
			},
			{Prompt: "second task", Model: "acme/m-2", Writes: run.WriteDeclaration{Declared: true}},
		},
		Verify:           []string{"go", "test", "./..."},
		ExecutionTimeout: 90 * time.Minute,
		BackgroundRoot:   "/bg",
		AdmissionRoot:    "/adm",
		MaxModelWorkers:  2,
		Worktree:         &worktree.Prepared{Name: "issue-204", Path: "/wt/issue-204", Branch: "run/issue-204", Head: "cafe1234"},
		PiExecutable:     "/usr/bin/pi",
		Debug:            true,
		NoTranscript:     true,
	}
}

// minimalStartRequest is the smallest request that still encodes.
func minimalStartRequest() Request {
	req := validStartRequest()
	req.Tasks = []run.Task{{Prompt: "p", Model: "acme/m-1"}}
	req.ExecutionTimeout = time.Hour
	req.Verify, req.Worktree = nil, nil
	req.Debug, req.NoTranscript = false, false
	return req
}

// bigUnicodePrompt is multi-byte text above the 4 KB a snapshot keeps.
func bigUnicodePrompt() string {
	return strings.Repeat("π→世界·✓ audit the run\n", 300)
}

func mustMarshalJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
