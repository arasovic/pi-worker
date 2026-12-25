// Package pi implements the pi-worker foreground worker. It launches the host
// Pi executable in RPC mode and drives it through a closed set of documented
// outbound JSONL request types.
package pi

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
)

// maxFrameBytes bounds one inbound JSONL record, and with it the memory a
// worker takes. Only a repeatingEvent gets near it.
const maxFrameBytes = 8 << 20

// repeatingEvent matches the start of an event that repeats the prompt or what
// a tool returned, up to the whole run in agent_end. Pi does not bound such an
// event, and a run can do without the content. A message of the assistant is
// not among them, because it says whether the turn ended with an error.
var repeatingEvent = regexp.MustCompile(`^\{"type":"(agent_end|turn_end|tool_execution_end|message_(start|end)","message":\{"role":"(user|toolResult))"`)

// eventHead matches what stands before the content of an event. That is its
// type, and for a tool the id and the name of the call. Whether the call failed
// comes after the content, but Pi keeps a failed call below the bound.
var eventHead = regexp.MustCompile(`^\{"type":"\w+"(,"\w+":"[^"\\]*")*`)

// errFrameTooLarge reports a JSONL record that exceeds the configured bound.
var errFrameTooLarge = errors.New("frame exceeds maximum record size")

// errEmptyFrame marks a parsed but empty JSONL record. It keeps empty frames
// as protocol violations instead of transport EOF.
var errEmptyFrame = errors.New("empty frame")

// transportError is a failed RPC stream. Its text hides the cause, which Unwrap
// gives.
type transportError struct {
	err error
}

func (e *transportError) Error() string { return "pi rpc stream failed" }

func (e *transportError) Unwrap() error { return e.err }

// ProtocolError reports a deterministic RPC protocol violation, such as
// malformed JSON, an empty or oversized frame, an unknown request ID or a
// response that does not match its request.
type ProtocolError struct {
	Message string
}

func (e *ProtocolError) Error() string { return "protocol error: " + e.Message }

func newProtocolError(format string, args ...any) error {
	return &ProtocolError{Message: fmt.Sprintf(format, args...)}
}

// ReadinessError reports that Pi or its provider/auth state rejected the
// worker before or during model activation.
type ReadinessError struct {
	Message string
}

func (e *ReadinessError) Error() string { return "pi not ready: " + e.Message }

// TaskError reports that the submitted prompt was rejected or produced no
// usable result.
type TaskError struct {
	Message string
}

func (e *TaskError) Error() string { return "task failed: " + e.Message }

// Outbound RPC request types. rpcClient.send writes these eight and no other,
// so direct RPC bash is out of reach.
const (
	requestGetAvailableModels         = "get_available_models"
	requestSetModel                   = "set_model"
	requestGetAvailableThinkingLevels = "get_available_thinking_levels"
	requestSetThinkingLevel           = "set_thinking_level"
	requestGetState                   = "get_state"
	requestPrompt                     = "prompt"
	requestAbort                      = "abort"
	requestGetLastAssistantText       = "get_last_assistant_text"
)

var allowedRequestTypes = map[string]bool{
	requestGetAvailableModels:         true,
	requestSetModel:                   true,
	requestGetAvailableThinkingLevels: true,
	requestSetThinkingLevel:           true,
	requestGetState:                   true,
	requestPrompt:                     true,
	requestAbort:                      true,
	requestGetLastAssistantText:       true,
}

// request is the outbound envelope. Callers never supply raw RPC JSON.
type request struct {
	ID       string        `json:"id,omitempty"`
	Type     string        `json:"type"`
	Provider string        `json:"provider,omitempty"`
	ModelID  string        `json:"modelId,omitempty"`
	Level    ThinkingLevel `json:"level,omitempty"`
	Message  string        `json:"message,omitempty"`
}

// ModelProjection is what is read of a catalog entry.
type ModelProjection struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
}

// rpcEvent is a frame from Pi that is not a response. Raw is the frame as
// frameReader returned it.
type rpcEvent struct {
	Type string
	Raw  json.RawMessage
}

// wireResponse is the projection of a response frame.
type wireResponse struct {
	ID      string          `json:"id"`
	Command string          `json:"command"`
	Success *bool           `json:"success"`
	Error   string          `json:"error"`
	Data    json.RawMessage `json:"data"`
}

// frameReader reads LF-delimited JSONL records of bounded size. A trailing CR
// is dropped.
type frameReader struct {
	br  *bufio.Reader
	max int
}

func newFrameReader(r io.Reader, max int) *frameReader {
	return &frameReader{br: bufio.NewReader(r), max: max}
}

// ReadFrame returns the next record without its terminating LF. It returns
// io.EOF at a clean or truncated end of stream and errFrameTooLarge for a
// record that exceeds the configured bound. A repeatingEvent over the bound is
// cut down to its eventHead instead.
func (r *frameReader) ReadFrame() ([]byte, error) {
	var record []byte
	for {
		chunk, err := r.br.ReadSlice('\n')
		// The rest of an event over the bound is read and dropped.
		if len(record) <= r.max {
			record = append(record, chunk...)
			if len(record) > r.max && !repeatingEvent.Match(record) {
				return nil, errFrameTooLarge
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			return nil, err
		}
		break
	}
	if len(record) > r.max {
		return append(eventHead.Find(record), '}'), nil
	}
	record = bytes.TrimSuffix(record, []byte("\n"))
	record = bytes.TrimSuffix(record, []byte("\r"))
	if len(record) == 0 {
		return nil, errEmptyFrame
	}
	return record, nil
}

// frameWriter writes LF-delimited JSONL records.
type frameWriter struct {
	bw *bufio.Writer
}

func newFrameWriter(w io.Writer) *frameWriter {
	return &frameWriter{bw: bufio.NewWriter(w)}
}

// WriteFrame marshals v as one JSONL record and flushes it.
func (w *frameWriter) WriteFrame(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode frame: %w", err)
	}
	if _, err := w.bw.Write(data); err != nil {
		return err
	}
	if err := w.bw.WriteByte('\n'); err != nil {
		return err
	}
	return w.bw.Flush()
}
