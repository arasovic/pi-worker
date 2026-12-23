package workerhost

import (
	"bytes"
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"github.com/arasovic/pi-worker/internal/durable"
	"github.com/arasovic/pi-worker/internal/pi"
)

// workerHostResponseSchemaVersion is the only wire schema version
// accepted and produced for a worker-host response frame.
const responseSchemaVersion = 1

// workerHostFrameKind names one worker-host response frame kind.
type frameKind string

const (
	// workerHostFrameProcessStart is one process-start notification: the
	// child host reports the identity of one Pi process it launched —
	// including every startup-retry identity, in launch order, before the
	// terminal result frame.
	frameProcessStart frameKind = "process-start"
	// workerHostFrameActivity is one activity notification: the child host
	// reports what the running worker's Pi subprocess is doing — on every
	// tool start and otherwise at most once per activity interval. There
	// may be any number of them before the terminal result frame.
	frameActivity frameKind = "activity"
	// workerHostFrameResult is the single terminal result frame carrying
	// exactly one pi.WorkerResult, preserved field for field.
	frameResult frameKind = "result"
)

// workerHostResponse is one decoded worker-host response frame.
type response struct {
	kind     frameKind
	workerID int // process-start and activity frames
	pid      int // process-start frames only
	activity pi.Activity
	result   pi.WorkerResult
}

// workerHostResponseJSON is the wire shape of one worker-host response
// frame. Result is an inline value so the payload key is always present
// on the wire for result frames; process-start frames carry only the two
// id fields.
type responseJSON struct {
	SchemaVersion int             `json:"schemaVersion"`
	Kind          string          `json:"kind"`
	WorkerID      *int            `json:"workerId,omitempty"`
	PID           *int            `json:"pid,omitempty"`
	Activity      json.RawMessage `json:"activity,omitempty"`
	Result        json.RawMessage `json:"result,omitempty"`
}

// encodeWorkerHostProcessStart validates one process identity and returns
// its response frame as JSON bytes.
func encodeProcessStart(workerID, pid int) ([]byte, error) {
	if workerID <= 0 {
		return nil, fmt.Errorf("encode worker host response: workerId must be positive, got %d", workerID)
	}
	if pid <= 0 {
		return nil, fmt.Errorf("encode worker host response: pid must be positive, got %d", pid)
	}
	data, err := json.Marshal(responseJSON{
		SchemaVersion: responseSchemaVersion,
		Kind:          string(frameProcessStart),
		WorkerID:      &workerID,
		PID:           &pid,
	})
	if err != nil {
		return nil, fmt.Errorf("encode worker host response: %w", err)
	}
	return data, nil
}

// encodeWorkerHostActivity validates one activity report and returns its
// response frame as JSON bytes. The same rules the strict decoder applies
// are enforced here, so an invalid activity is never put on the wire.
func encodeActivity(workerID int, activity pi.Activity) ([]byte, error) {
	if err := validateActivity(workerID, activity); err != nil {
		return nil, fmt.Errorf("encode worker host response: %w", err)
	}
	activityData, err := json.Marshal(activity)
	if err != nil {
		return nil, fmt.Errorf("encode worker host response: %w", err)
	}
	data, err := json.Marshal(responseJSON{
		SchemaVersion: responseSchemaVersion,
		Kind:          string(frameActivity),
		WorkerID:      &workerID,
		Activity:      activityData,
	})
	if err != nil {
		return nil, fmt.Errorf("encode worker host response: %w", err)
	}
	return data, nil
}

// validateWorkerHostActivity is the single activity rule shared by encode
// and decode: a positive worker identity, a non-negative call count, a
// non-zero event time, and a bounded projected tool name. The name is
// either a built-in name or the fixed unknown placeholder, so the byte
// bound is a backstop, not the projection itself.
func validateActivity(workerID int, activity pi.Activity) error {
	if workerID <= 0 {
		return fmt.Errorf("workerId must be positive, got %d", workerID)
	}
	if activity.ToolCalls < 0 {
		return fmt.Errorf("toolCalls must be >= 0, got %d", activity.ToolCalls)
	}
	if activity.LastEventAt.IsZero() {
		return fmt.Errorf("lastEventAt must not be zero")
	}
	if len(activity.LastTool) > 64 {
		return fmt.Errorf("lastTool must be at most 64 bytes, got %d", len(activity.LastTool))
	}
	return nil
}

// encodeWorkerHostResult returns the terminal result frame for one
// pi.WorkerResult as JSON bytes. The result is preserved verbatim: its
// fields pass through unchanged, and nothing is added, removed, or
// validated here — the strict decode side is what refuses invalid
// terminal results, and an invalid terminal result must never imply
// success.
func encodeResult(result pi.WorkerResult) ([]byte, error) {
	resultData, err := json.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("encode worker host response: %w", err)
	}
	data, err := json.Marshal(responseJSON{
		SchemaVersion: responseSchemaVersion,
		Kind:          string(frameResult),
		Result:        resultData,
	})
	if err != nil {
		return nil, fmt.Errorf("encode worker host response: %w", err)
	}
	return data, nil
}

// decodeWorkerHostResponse parses exactly one strict JSON document into a
// typed response frame. The input must be valid UTF-8; unknown fields,
// trailing data, a wrong schema version, an unknown kind, payload fields
// that do not belong to the kind, absent or null payload values, and an
// invalid terminal worker result are all rejected.
func decodeResponse(data []byte) (response, error) {
	if !utf8.Valid(data) {
		return response{}, fmt.Errorf("decode worker host response: input is not valid UTF-8")
	}
	var wire responseJSON
	if err := durable.DecodeStrict(bytes.NewReader(data), &wire); err != nil {
		return response{}, fmt.Errorf("decode worker host response: %w", err)
	}
	if wire.SchemaVersion != responseSchemaVersion {
		return response{}, fmt.Errorf("decode worker host response: schemaVersion must be %d, got %d", responseSchemaVersion, wire.SchemaVersion)
	}
	switch frameKind(wire.Kind) {
	case frameProcessStart:
		if wire.Result != nil {
			return response{}, fmt.Errorf("decode worker host response: process-start frame must not carry a result payload")
		}
		if wire.Activity != nil {
			return response{}, fmt.Errorf("decode worker host response: process-start frame must not carry an activity payload")
		}
		if wire.WorkerID == nil || wire.PID == nil {
			return response{}, fmt.Errorf("decode worker host response: process-start frame requires workerId and pid")
		}
		if *wire.WorkerID <= 0 {
			return response{}, fmt.Errorf("decode worker host response: process-start workerId must be positive, got %d", *wire.WorkerID)
		}
		if *wire.PID <= 0 {
			return response{}, fmt.Errorf("decode worker host response: process-start pid must be positive, got %d", *wire.PID)
		}
		return response{kind: frameProcessStart, workerID: *wire.WorkerID, pid: *wire.PID}, nil
	case frameActivity:
		if wire.PID != nil {
			return response{}, fmt.Errorf("decode worker host response: activity frame must not carry a pid payload")
		}
		if wire.Result != nil {
			return response{}, fmt.Errorf("decode worker host response: activity frame must not carry a result payload")
		}
		if wire.WorkerID == nil {
			return response{}, fmt.Errorf("decode worker host response: activity frame requires workerId")
		}
		if len(wire.Activity) == 0 || isJSONNull(wire.Activity) {
			return response{}, fmt.Errorf("decode worker host response: activity frame requires an activity payload")
		}
		var activity pi.Activity
		if err := durable.DecodeStrict(bytes.NewReader(wire.Activity), &activity); err != nil {
			return response{}, fmt.Errorf("decode worker host response: activity: %w", err)
		}
		if err := validateActivity(*wire.WorkerID, activity); err != nil {
			return response{}, fmt.Errorf("decode worker host response: activity: %w", err)
		}
		return response{kind: frameActivity, workerID: *wire.WorkerID, activity: activity}, nil
	case frameResult:
		if wire.WorkerID != nil || wire.PID != nil {
			return response{}, fmt.Errorf("decode worker host response: result frame must not carry a process identity payload")
		}
		if wire.Activity != nil {
			return response{}, fmt.Errorf("decode worker host response: result frame must not carry an activity payload")
		}
		if len(wire.Result) == 0 || isJSONNull(wire.Result) {
			return response{}, fmt.Errorf("decode worker host response: result frame requires a result payload")
		}
		var result pi.WorkerResult
		if err := durable.DecodeStrict(bytes.NewReader(wire.Result), &result); err != nil {
			return response{}, fmt.Errorf("decode worker host response: result: %w", err)
		}
		if err := validateResult(result); err != nil {
			return response{}, fmt.Errorf("decode worker host response: %w", err)
		}
		return response{kind: frameResult, result: result}, nil
	default:
		return response{}, fmt.Errorf("decode worker host response: unknown kind %q", wire.Kind)
	}
}

// validateWorkerHostTerminalResult checks the one property a terminal
// result must carry: a defined worker status. The worker itself always
// produces a defined status, so an absent or unknown status proves the
// terminal frame is invalid — and an invalid terminal result never
// implies success.
func validateResult(result pi.WorkerResult) error {
	switch result.Status {
	case pi.StatusCompleted, pi.StatusFailed, pi.StatusTimedOut,
		pi.StatusCancelled, pi.StatusUnavailable, pi.StatusError:
		return nil
	default:
		return fmt.Errorf("result status %q is not a defined worker status", result.Status)
	}
}

// isJSONNull reports whether raw holds the JSON null literal.
func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(raw, []byte("null"))
}
