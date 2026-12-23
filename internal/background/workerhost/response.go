package workerhost

import (
	"bytes"
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"github.com/arasovic/pi-worker/internal/durable"
	"github.com/arasovic/pi-worker/internal/pi"
)

// responseSchemaVersion is the only version of a response frame.
const responseSchemaVersion = 1

// frameKind names a response frame. A host sends any number of progress frames,
// then one result.
type frameKind string

const (
	frameProcessStart frameKind = "process-start" // one Pi process the host launched, retries included
	frameActivity     frameKind = "activity"      // what Pi is doing
	frameResult       frameKind = "result"        // the last frame
)

// response is one decoded response frame.
type response struct {
	kind     frameKind
	workerID int // process-start and activity frames
	pid      int // process-start frames only
	activity pi.Activity
	result   pi.WorkerResult
}

// responseJSON is a response frame. Each kind has its own fields.
type responseJSON struct {
	SchemaVersion int             `json:"schemaVersion"`
	Kind          string          `json:"kind"`
	WorkerID      *int            `json:"workerId,omitempty"`
	PID           *int            `json:"pid,omitempty"`
	Activity      json.RawMessage `json:"activity,omitempty"`
	Result        json.RawMessage `json:"result,omitempty"`
}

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

// validateActivity applies to both directions. LastTool is a built-in name or a
// fixed placeholder, so its length limit is only a backstop.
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

// encodeResult does not validate. The decoder refuses an invalid result, so one
// can never read as a success.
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

// decodeResponse reads one response frame. It refuses unknown fields and kinds,
// trailing data, and fields that do not belong to the kind.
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
	var frame response
	var err error
	switch frameKind(wire.Kind) {
	case frameProcessStart:
		frame, err = wire.processStart()
	case frameActivity:
		frame, err = wire.activity()
	case frameResult:
		frame, err = wire.result()
	default:
		err = fmt.Errorf("unknown kind %q", wire.Kind)
	}
	if err != nil {
		return response{}, fmt.Errorf("decode worker host response: %w", err)
	}
	return frame, nil
}

func (wire responseJSON) processStart() (response, error) {
	switch {
	case wire.Result != nil:
		return response{}, fmt.Errorf("process-start frame must not carry a result payload")
	case wire.Activity != nil:
		return response{}, fmt.Errorf("process-start frame must not carry an activity payload")
	case wire.WorkerID == nil || wire.PID == nil:
		return response{}, fmt.Errorf("process-start frame requires workerId and pid")
	case *wire.WorkerID <= 0:
		return response{}, fmt.Errorf("process-start workerId must be positive, got %d", *wire.WorkerID)
	case *wire.PID <= 0:
		return response{}, fmt.Errorf("process-start pid must be positive, got %d", *wire.PID)
	}
	return response{kind: frameProcessStart, workerID: *wire.WorkerID, pid: *wire.PID}, nil
}

func (wire responseJSON) activity() (response, error) {
	switch {
	case wire.PID != nil:
		return response{}, fmt.Errorf("activity frame must not carry a pid payload")
	case wire.Result != nil:
		return response{}, fmt.Errorf("activity frame must not carry a result payload")
	case wire.WorkerID == nil:
		return response{}, fmt.Errorf("activity frame requires workerId")
	case len(wire.Activity) == 0 || isJSONNull(wire.Activity):
		return response{}, fmt.Errorf("activity frame requires an activity payload")
	}
	var activity pi.Activity
	if err := durable.DecodeStrict(bytes.NewReader(wire.Activity), &activity); err != nil {
		return response{}, fmt.Errorf("activity: %w", err)
	}
	if err := validateActivity(*wire.WorkerID, activity); err != nil {
		return response{}, fmt.Errorf("activity: %w", err)
	}
	return response{kind: frameActivity, workerID: *wire.WorkerID, activity: activity}, nil
}

func (wire responseJSON) result() (response, error) {
	switch {
	case wire.WorkerID != nil || wire.PID != nil:
		return response{}, fmt.Errorf("result frame must not carry a process identity payload")
	case wire.Activity != nil:
		return response{}, fmt.Errorf("result frame must not carry an activity payload")
	case len(wire.Result) == 0 || isJSONNull(wire.Result):
		return response{}, fmt.Errorf("result frame requires a result payload")
	}
	var result pi.WorkerResult
	if err := durable.DecodeStrict(bytes.NewReader(wire.Result), &result); err != nil {
		return response{}, fmt.Errorf("result: %w", err)
	}
	if err := validateResult(result); err != nil {
		return response{}, err
	}
	return response{kind: frameResult, result: result}, nil
}

// validateResult requires a status that pi.Worker produces.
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
