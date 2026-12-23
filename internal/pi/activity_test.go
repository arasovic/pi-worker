package pi

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// A tool start is reported at once under the projected tool name. Other events
// are reported at most once per activityInterval, with the latest event time.
func TestActivityReportsToolStartsAndThrottlesTheRest(t *testing.T) {
	clock := &fakeClock{t: time.Unix(0, 0)}
	var got []Activity
	a := &activityAccumulator{workerID: 2, now: clock.now, observe: func(workerID int, activity Activity) {
		if workerID != 2 {
			t.Errorf("worker id = %d, want 2", workerID)
		}
		got = append(got, activity)
	}}
	at := func(second int64) time.Time { return time.Unix(second, 0).UTC() }
	steps := []struct {
		after     time.Duration
		typ, body string
		want      *Activity // nil when nothing is reported
	}{
		{0, "agent_start", `{}`, &Activity{LastEventAt: at(0)}},
		{time.Second, "tool_execution_start", `{"toolName":"bash","arguments":{"command":"secret"}}`,
			&Activity{ToolCalls: 1, LastTool: "bash", LastEventAt: at(1)}},
		{time.Second, "tool_execution_start", `{"toolName":"rm -rf /"}`,
			&Activity{ToolCalls: 2, LastTool: unknownName, LastEventAt: at(2)}},
		{activityInterval - time.Second, "message_update", `{}`, nil},
		{time.Second, "agent_start", `{}`, &Activity{ToolCalls: 2, LastTool: unknownName, LastEventAt: at(12)}},
	}
	for _, step := range steps {
		clock.advance(step.after)
		got = nil
		feed(t, a, rpcEvent{Type: step.typ, Raw: json.RawMessage(step.body)})
		var want []Activity
		if step.want != nil {
			want = []Activity{*step.want}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s at %v: reports = %+v, want %+v", step.typ, clock.now().Unix(), got, want)
		}
	}
}
