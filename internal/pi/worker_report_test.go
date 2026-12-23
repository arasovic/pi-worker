package pi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
)

func TestWorkerReportsOnlyATranscriptItKept(t *testing.T) {
	dir := newTranscriptDir(t)
	elsewhere := filepath.Join(t.TempDir(), "session.jsonl")
	nested := filepath.Join(dir, "sub", "session.jsonl")
	link := filepath.Join(dir, "link.jsonl")
	if err := os.MkdirAll(filepath.Dir(nested), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{elsewhere, nested} {
		if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(elsewhere, link); err != nil {
		t.Logf("no symlinks here: %v", err)
	}
	own := filepath.Join(dir, "fakepi-session.jsonl")
	tests := []struct {
		name  string
		dir   string
		named string // the session file Pi names, "" for its own
		want  string
	}{
		{name: "kept", dir: dir, want: own},
		{name: "no transcript directory"},
		{name: "a file elsewhere", dir: dir, named: elsewhere},
		{name: "a nested file", dir: dir, named: nested},
		{name: "an unclean path", dir: dir, named: dir + "/../worker-1/fakepi-session.jsonl"},
		{name: "a file never written", dir: dir, named: filepath.Join(dir, "never.jsonl")},
		{name: "a symlink", dir: dir, named: link},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scripted := answerScript("done")
			if tt.named != "" {
				named, err := json.Marshal(tt.named)
				if err != nil {
					t.Fatal(err)
				}
				scripted.Triggers["get_state"] = []script.Step{reply(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"medium","sessionFile":` + string(named) + `}`)}
			}

			result, _ := runScripted(t, context.Background(), New(fakePiBin), scripted, WorkerRequest{TranscriptDir: tt.dir})

			if result.Status != StatusCompleted || result.Transcript != tt.want {
				t.Errorf("result = (%q, transcript %q), want completed with %q", result.Status, result.Transcript, tt.want)
			}
			if tt.want != "" {
				if _, err := os.Stat(tt.want); err != nil {
					t.Errorf("transcript after the worker closed: %v", err)
				}
			}
		})
	}
}
