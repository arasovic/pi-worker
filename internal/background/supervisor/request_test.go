package supervisor

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
)

const minimalRequestJSON = `{"schemaVersion":1,"runId":"20250102T101112Z-4242","acceptedAt":"2025-01-02T10:11:12Z","workspace":"ws","tasks":[{"prompt":"p","model":"acme/m-1","writesDeclared":false}],"executionTimeout":"1h0m0s","backgroundRoot":"/bg","admissionRoot":"/adm","maxModelWorkers":2,"piExecutable":"/usr/bin/pi","debug":false}`

func TestRequestWire(t *testing.T) {
	encoded, err := encodeRequest(minimalStartRequest())
	if err != nil || string(encoded) != minimalRequestJSON {
		t.Fatalf("encodeRequest = %s, %v, want %s", encoded, err, minimalRequestJSON)
	}
	full := validStartRequest()
	full.Tasks[0].Prompt = bigUnicodePrompt()
	// A request at the task limit is still accepted.
	for len(full.Tasks) < run.MaxTasks {
		full.Tasks = append(full.Tasks, run.Task{Prompt: "p", Model: "acme/m-1", Writes: run.WriteDeclaration{Declared: true}})
	}
	encoded, err = encodeRequest(full)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := decodeRequest(encoded); err != nil || !reflect.DeepEqual(got, full) {
		t.Errorf("decodeRequest = %+v, %v, want %+v", got, err, full)
	}
}

// An older starter also names a records directory, which changes nothing.
func TestDecodeRequestAcceptsAnOlderStartersRunlogDir(t *testing.T) {
	for _, dir := range []string{"/runs", "relative/runs"} {
		older := strings.TrimSuffix(minimalRequestJSON, "}") + `,"runlogDir":"` + dir + `"}`
		if got, err := decodeRequest([]byte(older)); err != nil || !reflect.DeepEqual(got, minimalStartRequest()) {
			t.Errorf("runlogDir %q: decodeRequest = %+v, %v", dir, got, err)
		}
	}
}

func TestDecodeRequestRejects(t *testing.T) {
	for _, tc := range []struct{ name, data, want string }{
		{"unknown field", strings.TrimSuffix(minimalRequestJSON, "}") + `,"surprise":true}`, "unknown field"},
		{"trailing document", minimalRequestJSON + " {}", "trailing data"},
		{"invalid UTF-8", "{\"workspace\":\"\xff\"}", "not valid UTF-8"},
		{"wrong version", strings.Replace(minimalRequestJSON, `"schemaVersion":1`, `"schemaVersion":2`, 1), "schemaVersion must be 1, got 2"},
		{"bad base64", `{"schemaVersion":1,"tasks":[{"data":[{"path":"f.bin","content":"@@@"}]}]}`, "illegal base64"},
		{"bad duration", strings.Replace(minimalRequestJSON, "1h0m0s", "soon", 1), "not a valid duration"},
		{"invalid value", strings.Replace(minimalRequestJSON, `"ws"`, `""`, 1), "workspace is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := decodeRequest([]byte(tc.data)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

// The validator serves both directions of the wire.
func TestEncodeRequestRejects(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Request)
		want string
	}{
		{"run id", func(r *Request) { r.RunID = "bogus" }, "runId"},
		{"no acceptedAt", func(r *Request) { r.AcceptedAt = time.Time{} }, "acceptedAt is required"},
		{"local acceptedAt", func(r *Request) { r.AcceptedAt = r.AcceptedAt.In(time.FixedZone("CET", 3600)) }, "acceptedAt must be in UTC"},
		{"no workspace", func(r *Request) { r.Workspace = "" }, "workspace is required"},
		{"no tasks", func(r *Request) { r.Tasks = nil }, "at least one task is required"},
		{"too many tasks", func(r *Request) { r.Tasks = make([]run.Task, run.MaxTasks+1) }, "at most 3 tasks are supported"},
		{"no model", func(r *Request) { r.Tasks[0].Model = "" }, "model is required"},
		{"bad model", func(r *Request) { r.Tasks[0].Model = "claude" }, "provider/id"},
		{"bad thinking level", func(r *Request) { r.Tasks[0].ThinkingLevel = pi.ThinkingLevel("bogus") }, "thinkingLevel"},
		{"blank prompt", func(r *Request) { r.Tasks[0].Prompt = " \t\n " }, "prompt must not be blank"},
		{"writes without declaration", func(r *Request) { r.Tasks[0].Writes.Declared = false }, "write paths require writesDeclared"},
		{"mixed declaration", func(r *Request) { r.Tasks[1].Writes.Declared = false }, "all-or-none"},
		{"no data path", func(r *Request) { r.Tasks[0].Data[0].Path = "" }, "data path is required"},
		{"no timeout", func(r *Request) { r.ExecutionTimeout = 0 }, "executionTimeout must be positive"},
		{"no backgroundRoot", func(r *Request) { r.BackgroundRoot = "" }, "backgroundRoot is required"},
		{"no admissionRoot", func(r *Request) { r.AdmissionRoot = "" }, "admissionRoot is required"},
		{"no worker limit", func(r *Request) { r.MaxModelWorkers = 0 }, "maxModelWorkers must be positive"},
		{"bad worktree name", func(r *Request) { r.Worktree.Name = "Bad!" }, "invalid name"},
		{"foreign worktree branch", func(r *Request) { r.Worktree.Branch = "main" }, "branch must be run/"},
		{"no pi executable", func(r *Request) { r.PiExecutable = "" }, "piExecutable is required"},
		{"workspace not in UTF-8", func(r *Request) { r.Workspace = "/re\xffpo" }, `not valid UTF-8: "/re\xffpo"`},
		{"backgroundRoot not in UTF-8", func(r *Request) { r.BackgroundRoot = "/\xf6" }, `not valid UTF-8: "/\xf6"`},
		{"verify not in UTF-8", func(r *Request) { r.Verify = []string{"ls", "\xff"} }, `not valid UTF-8: "\xff"`},
		{"write path not in UTF-8", func(r *Request) { r.Tasks[1].Writes.Paths = []string{"\xff"} }, `not valid UTF-8: "\xff"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := validStartRequest()
			tc.edit(&req)
			if _, err := encodeRequest(req); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want %q", err, tc.want)
			}
		})
	}
}
