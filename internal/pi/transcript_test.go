package pi

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// contentUpdate is a message_update carrying one delta of the given kind.
func contentUpdate(kind, delta string) rpcEvent {
	raw, err := json.Marshal(map[string]any{
		"type":                  "message_update",
		"assistantMessageEvent": map[string]string{"type": kind, "delta": delta},
	})
	if err != nil {
		panic(err)
	}
	return rpcEvent{Type: "message_update", Raw: raw}
}

func messageEvent(typ, message string) rpcEvent {
	return rpcEvent{Type: typ, Raw: json.RawMessage(`{"type":"` + typ + `","message":` + message + `}`)}
}

func TestTranscriptText(t *testing.T) {
	start := event("message_start")
	text := func(delta string) rpcEvent { return contentUpdate("text_delta", delta) }
	tool := contentUpdate("toolcall_delta", "tool payload")

	unreadable := []rpcEvent{start}
	for _, raw := range []string{
		`not json`,
		`{}`,
		`{"assistantMessageEvent":null}`,
		`{"assistantMessageEvent":"not an object"}`,
		`{"assistantMessageEvent":{"delta":"no type"}}`,
		`{"assistantMessageEvent":{"type":"text_delta"}}`,
		`{"assistantMessageEvent":{"type":"text_delta","delta":null}}`,
		`{"assistantMessageEvent":{"type":"text_delta","delta":42}}`,
	} {
		unreadable = append(unreadable, rpcEvent{Type: "message_update", Raw: json.RawMessage(raw)})
	}
	unreadable = append(unreadable, text("valid"))

	tests := []struct {
		name   string
		stream []rpcEvent
		want   string
		deltas int // non-empty text deltas, which the wrap-up compares
	}{
		{"deltas join in order and survive the message end", []rpcEvent{start, text("Hello"), text(", "), text("world"), event("message_end")}, "Hello, world", 3},
		{"only text_delta is text", []rpcEvent{start, contentUpdate("thinking_delta", "reasoning"), tool, text(""), text("answer"), tool}, "answer", 1},
		{"an unreadable frame adds nothing", unreadable, "valid", 1},
		{"a message without text keeps the earlier text", []rpcEvent{start, text("first"), start, tool, start}, "first", 1},
		{"the text in flight wins", []rpcEvent{start, text("first"), start, tool, start, text("second")}, "second", 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &transcriptAccumulator{}
			feed(a, tt.stream...)
			if got, deltas := a.snapshot(), a.textDeltaCount(); got != tt.want || deltas != tt.deltas {
				t.Errorf("snapshot, deltas = %q, %d, want %q, %d", got, deltas, tt.want, tt.deltas)
			}
		})
	}
}

func TestTranscriptHowTheLastAssistantMessageEnded(t *testing.T) {
	end := func(fields string) rpcEvent { return messageEvent("message_end", `{"role":"assistant"`+fields+`}`) }
	begin := func(role string) rpcEvent { return messageEvent("message_start", `{"role":"`+role+`"}`) }
	failed := end(`,"stopReason":"error","errorMessage":"upstream failure"`)
	thinking := end(`,"content":[{"type":"thinking","thinking":"..."}],"stopReason":"length"`)

	tests := []struct {
		name    string
		stream  []rpcEvent
		failed  bool
		message string
		noText  bool
	}{
		{name: "error stop", stream: []rpcEvent{failed}, failed: true, message: "upstream failure"},
		{name: "user and tool messages keep the error", stream: []rpcEvent{failed, event("agent_end"), begin("user"), begin("toolResult")}, failed: true, message: "upstream failure"},
		{name: "a newer error stop brings its own text", stream: []rpcEvent{failed, end(`,"stopReason":"error"`)}, failed: true},
		{name: "a retry clears the error", stream: []rpcEvent{failed, begin("assistant")}},
		{name: "a clean stop clears the error", stream: []rpcEvent{failed, end(`,"stopReason":"stop"`)}},
		{name: "a missing stop reason clears the error", stream: []rpcEvent{failed, end("")}},
		{name: "a mistyped stop reason clears the error", stream: []rpcEvent{failed, end(`,"stopReason":42`)}},
		{name: "thinking only", stream: []rpcEvent{thinking}, noText: true},
		{name: "blank text", stream: []rpcEvent{end(`,"content":[{"type":"text","text":"   "},{"type":"text","text":" \ufeff\u2028"}]`)}, noText: true},
		{name: "text", stream: []rpcEvent{end(`,"content":[{"type":"text","text":"answer"}]`)}},
		{name: "no content is unknown", stream: []rpcEvent{end("")}},
		{name: "null content is unknown", stream: []rpcEvent{end(`,"content":null`)}},
		{name: "content that is no list is unknown", stream: []rpcEvent{end(`,"content":"unknown"`)}},
		{name: "a new message has not ended yet", stream: []rpcEvent{thinking, begin("assistant")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &transcriptAccumulator{}
			feed(a, tt.stream...)
			got := []any{a.assistantError(), a.assistantErrorMessage(), a.latestAssistantWithoutText()}
			if want := []any{tt.failed, tt.message, tt.noText}; !slices.Equal(got, want) {
				t.Errorf("error, message, without text = %v, want %v", got, want)
			}
		})
	}
}

// The text shares one budget of maxFrameBytes. The oldest bytes go first, and a
// cut never splits a rune.
func TestTranscriptKeepsTheNewestTextWithinItsBudget(t *testing.T) {
	chunk := strings.Repeat("界", 4096) // 12 KiB
	half, over := maxFrameBytes/len(chunk)/2, maxFrameBytes/len(chunk)+1
	tests := []struct {
		name           string
		earlier, later int // chunks in two messages
		want           int // bytes of the snapshot
		capacity       int // most bytes of storage
	}{
		{"the newer message evicts the older one", half, half + 1, (half + 1) * len(chunk), maxFrameBytes},
		{"a message over the budget loses its start", 0, over, maxFrameBytes - 2, maxFrameBytes},
		{"short messages take little memory", 1, 1, len(chunk), 4 * len(chunk)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &transcriptAccumulator{}
			for _, chunks := range []int{tt.earlier, tt.later} {
				feed(a, event("message_start"))
				for range chunks {
					feed(a, contentUpdate("text_delta", chunk))
				}
			}
			if got := a.snapshot(); len(got) != tt.want || !utf8.ValidString(got) {
				t.Errorf("snapshot = %d bytes, valid %v, want %d", len(got), utf8.ValidString(got), tt.want)
			}
			if cap(a.storage) > tt.capacity {
				t.Errorf("storage capacity = %d, want at most %d", cap(a.storage), tt.capacity)
			}
		})
	}
}
