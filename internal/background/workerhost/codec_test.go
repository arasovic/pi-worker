package workerhost

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/pi"
)

func validRequest() request {
	return request{
		workerID:         1,
		workspace:        "ws",
		model:            "acme/m-1",
		prompt:           "execute the focused task",
		piExecutable:     "/usr/bin/pi",
		executionTimeout: 5 * time.Minute,
	}
}

const minimalRequest = `{"schemaVersion":1,"workerId":1,"workspace":"ws","model":"acme/m-1","prompt":"execute the focused task","piExecutable":"/usr/bin/pi","executionTimeout":"5m0s"}`

func TestRequestWireForm(t *testing.T) {
	full := validRequest()
	full.workerID, full.thinkingLevel = 2, pi.ThinkingMax
	full.debugLog = "/state/20260930T120000Z-1/debug.log"
	full.debugStart = time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	full.transcriptDir = "/state/20260930T120000Z-1/worker-2"
	for _, tc := range []struct {
		req  request
		wire string
	}{
		{validRequest(), minimalRequest},
		{full, `{"schemaVersion":1,"workerId":2,"workspace":"ws","model":"acme/m-1","thinkingLevel":"max","prompt":"execute the focused task","piExecutable":"/usr/bin/pi","executionTimeout":"5m0s","debugLog":"/state/20260930T120000Z-1/debug.log","debugStart":"2026-09-30T12:00:00Z","transcriptDir":"/state/20260930T120000Z-1/worker-2"}`},
	} {
		data, err := encodeRequest(tc.req)
		if err != nil || string(data) != tc.wire {
			t.Errorf("encodeRequest = %s, %v\nwant %s", data, err, tc.wire)
		}
		if got, err := decodeRequest([]byte(tc.wire)); err != nil || got != tc.req {
			t.Errorf("decodeRequest = %+v, %v, want %+v", got, err, tc.req)
		}
	}
}

func TestEncodeRequestRefusesInvalidValues(t *testing.T) {
	const runDir = "/state/20260930T120000Z-1"
	debug := func(path string) func(*request) {
		return func(r *request) { r.debugLog, r.debugStart = path, time.Unix(1, 0).UTC() }
	}
	transcript := func(path string) func(*request) { return func(r *request) { r.transcriptDir = path } }
	for _, tc := range []struct {
		name string
		edit func(*request)
		want string
	}{
		{"zero worker id", func(r *request) { r.workerID = 0 }, "workerId must be positive"},
		{"no workspace", func(r *request) { r.workspace = "" }, "workspace is required"},
		{"no model", func(r *request) { r.model = "" }, "model is required"},
		{"model without a provider", func(r *request) { r.model = "/id" }, "provider/id"},
		{"unknown thinking level", func(r *request) { r.thinkingLevel = "turbo" }, "thinkingLevel is not a valid Pi thinking level"},
		{"prompt not UTF-8", func(r *request) { r.prompt = "\xff" }, "prompt is not valid UTF-8"},
		{"blank prompt", func(r *request) { r.prompt = "   " }, "prompt must not be blank"},
		{"no Pi executable", func(r *request) { r.piExecutable = "" }, "piExecutable is required"},
		{"no execution timeout", func(r *request) { r.executionTimeout = 0 }, "executionTimeout must be positive"},
		{"debug log without a start", func(r *request) { r.debugLog = runDir + "/debug.log" }, "must be set together"},
		{"debug start without a log", func(r *request) { r.debugStart = time.Unix(1, 0) }, "must be set together"},
		{"relative debug log", debug("run/debug.log"), "debugLog must be a clean absolute path"},
		{"unclean debug log", debug("/state/run/../debug.log"), "debugLog must be a clean absolute path"},
		{"debug log with another name", debug(runDir + "/snapshot.json"), "debugLog must be a clean absolute path"},
		{"relative transcript", transcript("20260930T120000Z-1/worker-1"), "transcriptDir must be a clean absolute path"},
		{"unclean transcript", transcript(runDir + "/x/../worker-1"), "transcriptDir must be a clean absolute path"},
		{"another worker's transcript", transcript(runDir + "/worker-2"), "transcriptDir must be a clean absolute path"},
		{"transcript with another name", transcript(runDir + "/session"), "transcriptDir must be a clean absolute path"},
		{"transcript outside a run directory", transcript("/tmp/worker-1"), "transcriptDir must be a clean absolute path"},
		{"transcript outside the debug log's run", func(r *request) {
			debug("/state/20260930T120000Z-2/debug.log")(r)
			r.transcriptDir = runDir + "/worker-1"
		}, "transcriptDir must be a clean absolute path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := validRequest()
			tc.edit(&req)
			if data, err := encodeRequest(req); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("encodeRequest = %s, %v, want %q", data, err, tc.want)
			}
		})
	}
}

func TestDecodeRequestIsStrict(t *testing.T) {
	swap := func(old, new string) string { return strings.Replace(minimalRequest, old, new, 1) }
	for _, tc := range []struct{ name, data, want string }{
		{"not UTF-8", swap("ws", "\xff"), "not valid UTF-8"},
		{"another schema", swap(`"schemaVersion":1`, `"schemaVersion":99`), "schemaVersion must be 1"},
		{"unknown field", swap(`{`, `{"added":1,`), "unknown field"},
		{"trailing data", minimalRequest + " {}", "trailing data"},
		{"bad duration", swap("5m0s", "soon"), "not a valid duration"},
		{"bad debug start", swap(`{`, `{"debugLog":"/r/debug.log","debugStart":"noon",`), "parsing time"},
		{"invalid value", swap(`"ws"`, `""`), "workspace is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := decodeRequest([]byte(tc.data)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("decodeRequest = %+v, %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestResponseWireForm(t *testing.T) {
	at := time.Date(2026, 9, 26, 21, 40, 12, 0, time.UTC)
	activity := pi.Activity{LastEventAt: at, LastTool: "bash", ToolCalls: 34}
	result := pi.WorkerResult{
		Model: "acme/m-1", RequestedThinkingLevel: pi.ThinkingMax, ThinkingLevel: pi.ThinkingMedium, ThinkingFallback: true,
		Warning: "warning", Explanation: "answer", Status: pi.StatusCompleted,
		DataFiles: []pi.DataFile{{Path: "a.txt", Bytes: 12, SHA256: strings.Repeat("a", 64)}},
		Usage:     &pi.Usage{Input: 10, Output: 5, TotalTokens: 15, Cost: pi.UsageCost{Total: 0.01}},
	}
	check := func(data []byte, err error, wire string, want response) {
		t.Helper()
		if err != nil || (wire != "" && string(data) != wire) {
			t.Errorf("encoded = %s, %v\nwant %s", data, err, wire)
		}
		if got, err := decodeResponse(data); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("decodeResponse = %+v, %v\nwant %+v", got, err, want)
		}
	}
	data, err := encodeProcessStart(2, 4242)
	check(data, err, `{"schemaVersion":1,"kind":"process-start","workerId":2,"pid":4242}`,
		response{kind: frameProcessStart, workerID: 2, pid: 4242})
	data, err = encodeActivity(2, activity)
	check(data, err, `{"schemaVersion":1,"kind":"activity","workerId":2,"activity":{"lastEventAt":"2026-09-26T21:40:12Z","lastTool":"bash","toolCalls":34}}`,
		response{kind: frameActivity, workerID: 2, activity: activity})
	data, err = encodeResult(result)
	check(data, err, "", response{kind: frameResult, result: result})
}

func TestEncodeRefusesAnImpossibleProgressFrame(t *testing.T) {
	ok := pi.Activity{LastEventAt: time.Unix(1, 0)}
	for name, encode := range map[string]func() ([]byte, error){
		"start of worker 0":    func() ([]byte, error) { return encodeProcessStart(0, 42) },
		"start of pid 0":       func() ([]byte, error) { return encodeProcessStart(1, 0) },
		"activity of worker 0": func() ([]byte, error) { return encodeActivity(0, ok) },
		"negative tool calls": func() ([]byte, error) {
			return encodeActivity(1, pi.Activity{LastEventAt: ok.LastEventAt, ToolCalls: -1})
		},
		"activity without a time": func() ([]byte, error) { return encodeActivity(1, pi.Activity{}) },
		"oversized tool name": func() ([]byte, error) {
			return encodeActivity(1, pi.Activity{LastEventAt: ok.LastEventAt, LastTool: strings.Repeat("x", 65)})
		},
	} {
		if data, err := encode(); err == nil {
			t.Errorf("%s: encoded %s", name, data)
		}
	}
}

func TestDecodeResponseIsStrict(t *testing.T) {
	const (
		result   = `"result":{"model":"acme/m-1","status":"completed"}`
		activity = `"activity":{"lastEventAt":"2026-09-26T21:40:12Z","toolCalls":1}`
	)
	// frame wraps the fields of one frame in the envelope.
	frame := func(fields string) string { return `{"schemaVersion":1,` + fields + "}" }
	for _, tc := range []struct{ name, data, want string }{
		{"not UTF-8", "\xff\xfe", "not valid UTF-8"},
		{"another schema", `{"schemaVersion":9,"kind":"result",` + result + "}", "schemaVersion must be 1"},
		{"unknown field", frame(`"kind":"result","added":1,` + result), "unknown field"},
		{"trailing data", frame(`"kind":"result",`+result) + " {}", "trailing data"},
		{"unknown kind", frame(`"kind":"telemetry"`), "unknown kind"},
		{"start with a result", frame(`"kind":"process-start","workerId":1,"pid":42,` + result), "must not carry a result payload"},
		{"start with an activity", frame(`"kind":"process-start","workerId":1,"pid":42,` + activity), "must not carry an activity payload"},
		{"start without a worker", frame(`"kind":"process-start","pid":42`), "requires workerId and pid"},
		{"start of worker 0", frame(`"kind":"process-start","workerId":0,"pid":42`), "workerId must be positive"},
		{"start of pid 0", frame(`"kind":"process-start","workerId":1,"pid":0`), "pid must be positive"},
		{"activity with a pid", frame(`"kind":"activity","workerId":1,"pid":42,` + activity), "must not carry a pid payload"},
		{"activity with a result", frame(`"kind":"activity","workerId":1,` + activity + "," + result), "must not carry a result payload"},
		{"activity without a worker", frame(`"kind":"activity",` + activity), "requires workerId"},
		{"activity without a payload", frame(`"kind":"activity","workerId":1`), "requires an activity payload"},
		{"null activity", frame(`"kind":"activity","workerId":1,"activity":null`), "requires an activity payload"},
		{"invalid activity", frame(`"kind":"activity","workerId":0,` + activity), "workerId must be positive"},
		{"unknown activity field", frame(`"kind":"activity","workerId":1,"activity":{"added":1}`), "unknown field"},
		{"result with a worker", frame(`"kind":"result","workerId":1,` + result), "must not carry a process identity payload"},
		{"result with an activity", frame(`"kind":"result",` + activity + "," + result), "must not carry an activity payload"},
		{"result without a payload", frame(`"kind":"result"`), "requires a result payload"},
		{"null result", frame(`"kind":"result","result":null`), "requires a result payload"},
		{"unknown result field", frame(`"kind":"result","result":{"added":1}`), "unknown field"},
		{"undefined status", frame(`"kind":"result","result":{"model":"acme/m-1","status":""}`), "not a defined worker status"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := decodeResponse([]byte(tc.data)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("decodeResponse = %+v, %v, want %q", got, err, tc.want)
			}
		})
	}
}
