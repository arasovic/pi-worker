package pi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// tracer is an eventTrace and the lines it wrote.
type tracer struct {
	eventTrace
	out bytes.Buffer
}

func newTracer() *tracer {
	tr := &tracer{}
	tr.debug = NewDebugSink(&tr.out).Worker(1)
	return tr
}

// send passes frames to the trace under the type each one names.
func (tr *tracer) send(frames ...string) {
	for _, frame := range frames {
		var head struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal([]byte(frame), &head)
		if head.Type == "" {
			head.Type = "message_update"
		}
		tr.event(head.Type, []byte(frame))
	}
}

// expect compares every line so far, without the worker label.
func (tr *tracer) expect(t *testing.T, want ...string) {
	t.Helper()
	var got []string
	if tr.out.Len() > 0 {
		for _, body := range debugBodies(t, tr.out.String()) {
			got = append(got, strings.TrimPrefix(body, "worker=1 "))
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("lines = %q, want %q", got, want)
	}
}

func update(subtype string) string {
	return `{"type":"message_update","assistantMessageEvent":{"type":"` + subtype + `"}}`
}

func toolStarted(id, tool string) string {
	return fmt.Sprintf(`{"type":"tool_execution_start","toolCallId":%q,"toolName":%q}`, id, tool)
}

func toolEnded(id, tool string) string {
	return fmt.Sprintf(`{"type":"tool_execution_end","toolCallId":%q,"toolName":%q}`, id, tool)
}

func TestEventTraceLogsAModelPhaseOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := newTracer()
		for _, subtype := range []string{"thinking_start", "thinking_delta", "thinking_end"} {
			tr.send(update(subtype))
			time.Sleep(30 * time.Second)
		}
		tr.send(update("text_start"), update("text_delta"), update("text_end"),
			update("toolcall_start"), update("toolcall_delta"), update("toolcall_end"))
		// None of these names a known phase, whatever else the frame says.
		tr.send(
			`{"type":"message_update","assistantMessageEvent":{}}`,
			`{"type":"message_update"}`,
			`{"type":"message_update","assistantMessageEvent":{"type":"text_delta"}`,
			update("unknown"), update("start"), update("done"), update("error"),
			`{"type":"message_update","type":"text_delta","content":{"type":"text_delta"}}`,
		)
		tr.expect(t,
			"phase=model-thinking elapsed=0s", "phase=model-output elapsed=1m30s",
			"phase=model-tool-call elapsed=1m30s", "phase=model-activity elapsed=1m30s")
	})
}

func TestEventTraceReportsWhyABashCallFailed(t *testing.T) {
	tests := []struct {
		name, tool, kind, text string
		want                   string
	}{
		{"nonzero exit", "bash", "text", "stdout-secret\n\nCommand exited with code 7", "cause=nonzero-exit exit-code=7"},
		{"timeout", "bash", "text", "output-secret\n\nCommand timed out after 10 seconds", "cause=timeout"},
		{"command aborted", "bash", "text", "Command aborted", "cause=cancelled"},
		{"operation aborted", "bash", "text", "Operation aborted", "cause=cancelled"},
		{"another tool", "read", "text", "Command exited with code 7", "cause=unknown"},
		{"exit code zero", "bash", "text", "output-secret\n\nCommand exited with code 0", "cause=unknown"},
		{"not a text entry", "bash", "image", "output-secret\n\nCommand aborted", "cause=unknown"},
		{"status not last", "bash", "text", "Command exited with code 7\n\nstdout-secret", "cause=unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr := newTracer()
			result := fmt.Sprintf(`{"content":[{"type":%q,"text":%q}]}`, tt.kind, tt.text)
			tr.send(fmt.Sprintf(`{"type":"tool_execution_end","toolName":%q,"isError":true,"result":%s}`, tt.tool, result))
			// A success never gets a cause.
			tr.send(fmt.Sprintf(`{"type":"tool_execution_end","toolName":%q,"isError":false,"result":%s}`, tt.tool, result))
			tr.expect(t, "tool="+tt.tool+" status=failed "+tt.want, "tool="+tt.tool+" status=completed")
		})
	}
}

func TestEventTraceLogsOnlySafeToolFields(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := newTracer()
		tr.send(
			`{"type":"tool_execution_start","toolCallId":"call-a","toolName":"read","args":{"pattern":"ARG-SECRET"}}`,
			`{"type":"tool_execution_update","toolCallId":"call-a","toolName":"read","partialResult":{"content":[{"type":"text","text":"PART-SECRET"}]}}`,
			toolStarted("call-b", "bash"),
		)
		time.Sleep(time.Second)
		tr.send(`{"type":"tool_execution_end","toolCallId":"call-b","toolName":"bash","result":{},"isError":true}`)
		time.Sleep(2 * time.Second)
		tr.send(`{"type":"tool_execution_end","toolCallId":"call-a","toolName":"read","result":{"content":[{"type":"text","text":"RESULT-SECRET"}]}}`)
		tr.send(toolStarted("call-c", "NAME-SECRET"+strings.Repeat("y", 10_000)))
		tr.expect(t,
			"tool=read status=started", "tool=bash status=started",
			"tool=bash status=failed duration=1s cause=unknown", "tool=read status=completed duration=3s",
			"tool=unknown status=started")
	})
}

func TestEventTraceTimesOnlyUsableToolCallIDs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		oversized, atLimit := strings.Repeat("x", toolCallIDMaxBytes+1), strings.Repeat("y", toolCallIDMaxBytes)
		tr := newTracer()
		tr.send(toolStarted("", "read"), toolStarted(oversized, "read"), toolStarted(atLimit, "read"))
		if len(tr.toolStarts) != 1 {
			t.Errorf("kept %d start times, want only the id at the limit", len(tr.toolStarts))
		}
		time.Sleep(time.Second)
		tr.send(toolEnded("", "read"), toolEnded(oversized, "read"), toolEnded(atLimit, "read"))
		// A finished id starts from nothing when it is used again.
		tr.send(toolStarted(atLimit, "read"))
		time.Sleep(3 * time.Second)
		tr.send(toolEnded(atLimit, "read"))
		tr.expect(t,
			"tool=read status=started", "tool=read status=started", "tool=read status=started",
			"tool=read status=completed", "tool=read status=completed", "tool=read status=completed duration=1s",
			"tool=read status=started", "tool=read status=completed duration=3s")
	})
}

func TestEventTraceBoundsKeptToolStarts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := newTracer()
		var want []string
		send := func(line string, frames ...string) {
			tr.send(frames...)
			want = append(want, line)
		}
		for i := range toolStartCap + 1 {
			send("tool=read status=started", toolStarted(fmt.Sprintf("call-%d", i), "read"))
		}
		if len(tr.toolStarts) != toolStartCap {
			t.Fatalf("kept %d start times, want the cap %d", len(tr.toolStarts), toolStartCap)
		}
		// With the map full, a tracked id still takes a new start time.
		time.Sleep(10 * time.Second)
		send("tool=read status=started", toolStarted("call-0", "read"))
		time.Sleep(6 * time.Second)
		send("tool=read status=completed duration=6s", toolEnded("call-0", "read"))
		send("tool=read status=completed duration=16s", toolEnded("call-1", "read"))
		send("tool=read status=completed", toolEnded(fmt.Sprintf("call-%d", toolStartCap), "read"))
		tr.expect(t, want...)
		if len(tr.toolStarts) != toolStartCap-2 {
			t.Errorf("kept %d start times, want the two finished ones gone", len(tr.toolStarts))
		}
	})
}

func TestEventTraceSuppressesOtherEvents(t *testing.T) {
	tr := newTracer()
	tr.send(
		`{"type":"agent_start"}`,
		`{"type":"agent_end","messages":[],"willRetry":false}`,
		`{"type":"turn_start"}`,
		`{"type":"turn_end","message":{},"toolResults":[]}`,
		`{"type":"message_start"}`,
		`{"type":"message_end","message":{"role":"assistant","content":[]}}`,
		`{"type":"tool_execution_update","toolCallId":"c","toolName":"read","partialResult":{}}`,
		`{"type":"unknown-event-SECRET","payload":"PAYLOAD-SECRET"}`,
		settledFrame,
	)
	tr.expect(t, "phase=settled")
}
