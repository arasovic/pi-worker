package pi

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestParseThinkingLevelAcceptsOnlyDocumentedValues(t *testing.T) {
	for _, value := range []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"} {
		if got, ok := ParseThinkingLevel(value); !ok || string(got) != value {
			t.Errorf("ParseThinkingLevel(%q) = (%q, %v), want it accepted", value, got, ok)
		}
	}
	for _, value := range []string{"", "MAX", " max", "max ", "ultra", "none"} {
		if got, ok := ParseThinkingLevel(value); ok || got != "" {
			t.Errorf("ParseThinkingLevel(%q) = (%q, %v), want it refused", value, got, ok)
		}
	}
}

func TestSendWritesOnlyTheEightDocumentedTypes(t *testing.T) {
	documented := []string{
		"get_available_models", "set_model", "get_available_thinking_levels", "set_thinking_level",
		"get_state", "prompt", "abort", "get_last_assistant_text",
	}
	var wire bytes.Buffer
	client := &rpcClient{out: newFrameWriter(&wire)}
	for _, kind := range documented {
		wire.Reset()
		if _, err := client.send(request{Type: kind}); err != nil || !strings.Contains(wire.String(), `"type":"`+kind+`"`) {
			t.Errorf("send(%q) = %v, wrote %q", kind, err, wire.String())
		}
	}
	wire.Reset()
	for _, kind := range []string{"bash", "steer", "clear_queue", "follow_up", "response", "event", "get_prompt_templates", "cycle_thinking_level", ""} {
		if _, err := client.send(request{Type: kind}); err == nil {
			t.Errorf("send(%q) succeeded, want it refused", kind)
		}
	}
	if wire.Len() != 0 {
		t.Errorf("refused requests reached the wire: %q", wire.String())
	}
}

func TestRequestsAreWrittenAsOneJSONLineEach(t *testing.T) {
	var wire bytes.Buffer
	writer := newFrameWriter(&wire)
	for _, req := range []request{
		{ID: "r1", Type: "set_model", Provider: "acme", ModelID: "m-1"},
		{ID: "r2", Type: "prompt", Message: "two\nlines"},
		{ID: "r3", Type: "set_thinking_level", Level: ThinkingMax},
		{Type: "get_last_assistant_text"},
	} {
		if err := writer.WriteFrame(req); err != nil {
			t.Fatalf("WriteFrame = %v", err)
		}
	}
	want := `{"id":"r1","type":"set_model","provider":"acme","modelId":"m-1"}
{"id":"r2","type":"prompt","message":"two\nlines"}
{"id":"r3","type":"set_thinking_level","level":"max"}
{"type":"get_last_assistant_text"}
`
	if wire.String() != want {
		t.Errorf("wire = %q, want %q", wire.String(), want)
	}
}

func TestFrameReader(t *testing.T) {
	// Longer than the bound and than the reader's own buffer.
	long := strings.Repeat("x", 10_000) + "\n"
	tests := []struct {
		name, stream string
		want         string
		err          error
	}{
		{name: "trailing CR dropped", stream: "{\"a\":1}\r\n", want: `{"a":1}`},
		{name: "oversized record", stream: long, err: errFrameTooLarge},
		{name: "oversized response", stream: `{"id":"r1","type":"response","data":{"` + long, err: errFrameTooLarge},
		{name: "oversized assistant message", stream: `{"type":"message_end","message":{"role":"assistant","` + long, err: errFrameTooLarge},
		{name: "oversized prompt", stream: `{"type":"message_start","message":{"role":"user","` + long, want: `{"type":"message_start"}`},
		{name: "oversized tool result", stream: `{"type":"message_end","message":{"role":"toolResult","` + long, want: `{"type":"message_end"}`},
		{
			name:   "oversized tool end",
			stream: `{"type":"tool_execution_end","toolCallId":"c1","toolName":"read","result":{"` + long,
			want:   `{"type":"tool_execution_end","toolCallId":"c1","toolName":"read"}`,
		},
		{name: "oversized turn end", stream: `{"type":"turn_end","message":{"role":"assistant","` + long, want: `{"type":"turn_end"}`},
		{name: "oversized agent end", stream: `{"type":"agent_end","messages":["` + long, want: `{"type":"agent_end"}`},
		{name: "empty record", stream: "\n", err: errEmptyFrame},
		{name: "end of stream", stream: "", err: io.EOF},
		{name: "truncated record", stream: `{"type":"agent`, err: io.EOF},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := newFrameReader(strings.NewReader(tt.stream), 50)
			frame, err := reader.ReadFrame()
			if string(frame) != tt.want || !errors.Is(err, tt.err) {
				t.Errorf("ReadFrame = (%q, %v), want (%q, %v)", frame, err, tt.want, tt.err)
			}
			if rest, next := reader.ReadFrame(); err == nil && !errors.Is(next, io.EOF) {
				t.Errorf("the record left %q behind", rest)
			}
		})
	}
}
