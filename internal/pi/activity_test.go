package pi

import (
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"
)

// A tool start is reported at once under the projected tool name. Other events
// are reported at most once per activityInterval, with the latest event time.
func TestActivityReportsToolStartsAndThrottlesTheRest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got []Activity
		a := &activityAccumulator{workerID: 2, observe: func(workerID int, activity Activity) {
			if workerID != 2 {
				t.Errorf("worker id = %d, want 2", workerID)
			}
			got = append(got, activity)
		}}
		for _, step := range []struct {
			after     time.Duration
			typ, body string
			reports   int
			want      Activity
		}{
			{0, "agent_start", `{}`, 1, Activity{}},
			{time.Second, "tool_execution_start", `{"toolName":"bash","arguments":{"command":"secret"}}`, 1, Activity{ToolCalls: 1, LastTool: "bash"}},
			{time.Second, "tool_execution_start", `{"toolName":"rm -rf /"}`, 1, Activity{ToolCalls: 2, LastTool: unknownName}},
			{activityInterval - time.Second, "message_update", `{}`, 0, Activity{}},
			{time.Second, "agent_start", `{}`, 1, Activity{ToolCalls: 2, LastTool: unknownName}},
		} {
			time.Sleep(step.after)
			got = nil
			feed(t, a, rpcEvent{Type: step.typ, Raw: json.RawMessage(step.body)})
			if len(got) != step.reports {
				t.Fatalf("%s: reports = %+v, want %d", step.typ, got, step.reports)
			}
			if step.reports == 0 {
				continue
			}
			if now := time.Now(); !got[0].LastEventAt.Equal(now) || got[0].LastEventAt.Location() != time.UTC {
				t.Errorf("%s: last event at %v, want %v in UTC", step.typ, got[0].LastEventAt, now)
			}
			if got[0].ToolCalls != step.want.ToolCalls || got[0].LastTool != step.want.LastTool {
				t.Errorf("%s: report = %+v, want %+v", step.typ, got[0], step.want)
			}
		}
	})
}
