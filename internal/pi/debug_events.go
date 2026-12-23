package pi

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

// Tool call ids come from Pi, so the start times kept for durations are
// bounded in number and id length. A call over either bound, or with no id, is
// logged without a duration.
const (
	toolStartCap       = 64
	toolCallIDMaxBytes = 128
)

// eventTrace writes Pi's events to the debug log. Only fixed words, built-in
// tool names, durations and an exit code get there. Content, arguments, output
// and unknown names never do.
type eventTrace struct {
	debug      *WorkerScope
	phase      string
	toolStarts map[string]time.Time
}

// event logs one event. Types not listed are not logged.
func (t *eventTrace) event(eventType string, frame []byte) {
	switch eventType {
	case "message_update":
		t.messageUpdate(frame)
	case "tool_execution_start":
		t.toolStart(frame)
	case "tool_execution_end":
		t.toolEnd(frame)
	case eventAgentSettled:
		t.debug.logTerminal(debugSettled)
	}
}

// messageUpdate logs when the model moves to another phase. The heartbeat
// covers a phase that lasts.
func (t *eventTrace) messageUpdate(frame []byte) {
	var update struct {
		AssistantMessageEvent struct {
			Type string `json:"type"`
		} `json:"assistantMessageEvent"`
	}
	phase := debugModelActivity
	if err := json.Unmarshal(frame, &update); err == nil {
		phase = modelPhase(update.AssistantMessageEvent.Type)
	}
	if phase == t.phase {
		return
	}
	t.phase = phase
	t.debug.Log(phase, "elapsed="+t.debug.elapsed())
}

// toolCall is what a tool execution event is read for. A frame that does not
// fit is logged with whatever did.
type toolCall struct {
	ToolCallID string `json:"toolCallId"`
	ToolName   string `json:"toolName"`
	IsError    bool   `json:"isError"`
}

func (t *eventTrace) toolStart(frame []byte) {
	var call toolCall
	_ = json.Unmarshal(frame, &call)
	if id := call.ToolCallID; id != "" && len(id) <= toolCallIDMaxBytes {
		if _, tracked := t.toolStarts[id]; tracked || len(t.toolStarts) < toolStartCap {
			if t.toolStarts == nil {
				t.toolStarts = make(map[string]time.Time)
			}
			t.toolStarts[id] = time.Now()
		}
	}
	t.debug.Log("tool="+toolName(call.ToolName), debugStarted)
}

func (t *eventTrace) toolEnd(frame []byte) {
	var call toolCall
	_ = json.Unmarshal(frame, &call)
	fields := []string{debugCompleted}
	if call.IsError {
		fields[0] = debugFailed
	}
	if started, ok := t.toolStarts[call.ToolCallID]; ok {
		delete(t.toolStarts, call.ToolCallID)
		fields = append(fields, "duration="+milliseconds(time.Since(started)))
	}
	if call.IsError {
		cause, exitCode := bashFailureCause(call.ToolName, frame)
		fields = append(fields, "cause="+cause)
		if exitCode != "" {
			fields = append(fields, "exit-code="+exitCode)
		}
	}
	t.debug.Log("tool="+toolName(call.ToolName), fields...)
}

// unknownName stands for any tool name outside allowedToolNames.
const unknownName = "unknown"

// allowedToolNames is the built-in tool set from docs/pi-cli-surface.md.
var allowedToolNames = map[string]bool{
	"read":  true,
	"bash":  true,
	"edit":  true,
	"write": true,
	"grep":  true,
	"find":  true,
	"ls":    true,
}

func toolName(name string) string {
	if !allowedToolNames[name] {
		return unknownName
	}
	return name
}

// modelPhase maps the assistantMessageEvent types Pi emits onto a phase.
func modelPhase(subtype string) string {
	switch subtype {
	case "thinking_start", "thinking_delta", "thinking_end":
		return debugModelThinking
	case "text_start", "text_delta", "text_end":
		return debugModelOutput
	case "toolcall_start", "toolcall_delta", "toolcall_end":
		return debugModelToolCall
	default:
		return debugModelActivity
	}
}

// The status lines Pi ends the output of a failed bash call with.
var (
	bashExited   = regexp.MustCompile(`^Command exited with code ([1-9][0-9]{0,9})$`)
	bashTimedOut = regexp.MustCompile(`^Command timed out after [0-9]+(\.[0-9]+)? seconds$`)
	bashAborted  = regexp.MustCompile(`^(Command|Operation) aborted$`)
)

// bashFailureCause reads why a bash call failed from its status line. Nothing
// else of the output is returned.
func bashFailureCause(tool string, frame []byte) (cause, exitCode string) {
	if tool != "bash" {
		return "unknown", ""
	}
	status := finalBashStatus(lastResultText(frame))
	if exited := bashExited.FindStringSubmatch(status); exited != nil {
		return "nonzero-exit", exited[1]
	}
	switch {
	case bashTimedOut.MatchString(status):
		return "timeout", ""
	case bashAborted.MatchString(status):
		return "cancelled", ""
	default:
		return "unknown", ""
	}
}

// lastResultText returns the last entry of a tool result if it is text.
func lastResultText(frame []byte) string {
	var event struct {
		Result struct {
			Content []json.RawMessage `json:"content"`
		} `json:"result"`
	}
	if json.Unmarshal(frame, &event) != nil || len(event.Result.Content) == 0 {
		return ""
	}
	var entry struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(event.Result.Content[len(event.Result.Content)-1], &entry) != nil || entry.Type != "text" {
		return ""
	}
	return entry.Text
}

// finalBashStatus returns what follows the last blank line, or the whole text
// when a command without output left only the status.
func finalBashStatus(text string) string {
	if i := strings.LastIndex(text, "\n\n"); i >= 0 {
		return text[i+2:]
	}
	return text
}
