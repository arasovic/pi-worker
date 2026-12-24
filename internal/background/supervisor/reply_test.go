package supervisor

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
)

const acceptedReplyJSON = `{"schemaVersion":1,"accepted":{"schemaVersion":1,"runId":"20260901T120000Z-4242","state":"accepted","terminal":false,"acceptedAt":"2026-09-01T12:00:00Z","updatedAt":"2026-09-01T12:00:00Z","workspace":"/ws","supervisor":{"pid":1,"createTime":100},"workers":[{"workerId":1,"state":"queued","acceptedAt":"2026-09-01T12:00:00Z","queueDeadline":"2026-09-01T12:15:00Z","executionTimeout":"1m0s","task":{"model":"fake/model","thinkingLevel":"low","prompt":"do the thing","promptTruncated":false,"writesDeclared":true,"writes":["a.txt"],"data":[{"path":"readme.md","byteCount":11,"sha256":"b94d27b9934d3e08a52e52d7da7dabfac484efe37a5380ee9088f7ace2efcde9"}]}}]}}`

// acceptedSnapshot is the snapshot acceptedReplyJSON carries.
func acceptedSnapshot() snapshot.Snapshot {
	now := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	return snapshot.Snapshot{
		SchemaVersion: 1,
		RunID:         "20260901T120000Z-4242",
		State:         snapshot.RunAccepted,
		AcceptedAt:    now,
		UpdatedAt:     now,
		Workspace:     "/ws",
		Supervisor:    snapshot.ProcessIdentity{PID: 1, CreateTime: 100},
		Workers: []snapshot.Worker{{
			WorkerID:         1,
			State:            snapshot.WorkerQueued,
			AcceptedAt:       now,
			QueueDeadline:    now.Add(15 * time.Minute),
			ExecutionTimeout: "1m0s",
			Task: run.TaskProjection{
				Model:          "fake/model",
				ThinkingLevel:  string(pi.ThinkingLow),
				Prompt:         "do the thing",
				WritesDeclared: true,
				Writes:         []string{"a.txt"},
				Data:           []pi.DataFile{{Path: "readme.md", Bytes: 11, SHA256: "b94d27b9934d3e08a52e52d7da7dabfac484efe37a5380ee9088f7ace2efcde9"}},
			},
		}},
	}
}

// runningSnapshot is a valid snapshot that is past acceptance.
func runningSnapshot() snapshot.Snapshot {
	snap := acceptedSnapshot()
	return snap.WorkerStarted(1, snapshot.Launch{
		Process:   snapshot.ProcessIdentity{PID: 7, CreateTime: 200},
		StartedAt: snap.AcceptedAt.Add(time.Second),
	})
}

func TestReplyWire(t *testing.T) {
	const rejected = `{"schemaVersion":1,"rejected":"boom"}`
	if got, err := encodeAccepted(acceptedSnapshot()); err != nil || string(got) != acceptedReplyJSON {
		t.Errorf("encodeAccepted = %s, %v, want %s", got, err, acceptedReplyJSON)
	}
	if got, err := encodeRejected("boom"); err != nil || string(got) != rejected {
		t.Errorf("encodeRejected = %s, %v, want %s", got, err, rejected)
	}
	got, err := decodeReply([]byte(acceptedReplyJSON))
	if err != nil || !got.accepted() || !reflect.DeepEqual(got.snapshot, acceptedSnapshot()) {
		t.Errorf("decodeReply = %+v, %v, want the accepted snapshot", got, err)
	}
	got, err = decodeReply([]byte(rejected))
	if err != nil || got.accepted() || got.reason != "boom" {
		t.Errorf("decodeReply = %+v, %v, want the rejection", got, err)
	}
}

func TestEncodeReplyRejects(t *testing.T) {
	accepted := func(snap snapshot.Snapshot) func() ([]byte, error) {
		return func() ([]byte, error) { return encodeAccepted(snap) }
	}
	rejected := func(reason string) func() ([]byte, error) {
		return func() ([]byte, error) { return encodeRejected(reason) }
	}
	invalid := acceptedSnapshot()
	invalid.Workspace = ""
	for _, tc := range []struct {
		name   string
		encode func() ([]byte, error)
		want   string
	}{
		{"no reason", rejected(""), "must not be blank"},
		{"blank reason", rejected(" \t\n "), "must not be blank"},
		{"reason not UTF-8", rejected("bad\xff"), "not valid UTF-8"},
		{"invalid snapshot", accepted(invalid), "workspace must not be empty"},
		{"snapshot past acceptance", accepted(runningSnapshot()), `state must be "accepted", got "running"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.encode(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestDecodeReplyRejects(t *testing.T) {
	// with adds a key to the accepted document.
	with := func(field string) string { return strings.TrimSuffix(acceptedReplyJSON, "}") + "," + field + "}" }
	running := runningSnapshot()
	for _, tc := range []struct{ name, data, want string }{
		{"unknown field", with(`"surprise":true`), "unknown field"},
		{"trailing document", acceptedReplyJSON + " {}", "trailing data"},
		{"invalid UTF-8", "{\"rejected\":\"\xff\"}", "not valid UTF-8"},
		{"wrong version", `{"schemaVersion":2}`, "schemaVersion must be 1, got 2"},
		{"neither key", `{"schemaVersion":1}`, "exactly one of accepted or rejected is required"},
		{"both keys", with(`"rejected":"boom"`), "mutually exclusive"},
		{"both keys, one null", with(`"rejected":null`), "mutually exclusive"},
		{"null accepted", `{"schemaVersion":1,"accepted":null}`, "accepted must not be null"},
		{"null rejected", `{"schemaVersion":1,"rejected":null}`, "rejected must not be null"},
		{"empty reason", `{"schemaVersion":1,"rejected":""}`, "rejected reason must not be blank"},
		{"blank reason", `{"schemaVersion":1,"rejected":" \t "}`, "rejected reason must not be blank"},
		{"invalid snapshot", strings.Replace(acceptedReplyJSON, `"/ws"`, `""`, 1), "accepted snapshot is invalid: workspace must not be empty"},
		{"snapshot past acceptance", string(mustMarshalJSON(t, replyJSON{SchemaVersion: 1, Snapshot: &running})),
			`snapshot state must be "accepted", got "running"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := decodeReply([]byte(tc.data)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want %q", err, tc.want)
			}
		})
	}
}
