package pi

import (
	"encoding/json"
	"time"
)

// activityInterval is the least time between two reports when no tool starts.
const activityInterval = 10 * time.Second

// activityAccumulator turns the event stream into Activity reports. A tool start
// is reported at once, other events at most once per activityInterval. There is
// no timer, so it decides as events arrive.
type activityAccumulator struct {
	workerID int
	observe  ActivityObserver
	// now is time.Now except in tests.
	now      func() time.Time
	lastCall time.Time
	activity Activity
}

// OnEvent never returns an error, because a report must not fail a run.
func (a *activityAccumulator) OnEvent(event rpcEvent) error {
	now := a.now().UTC()
	a.activity.LastEventAt = now
	if event.Type == "tool_execution_start" {
		var projection struct {
			ToolName string `json:"toolName"`
		}
		// Malformed and unknown fields are opaque. A bad projection reports the fixed
		// unknown tool name. The raw name never travels.
		_ = json.Unmarshal(event.Raw, &projection)
		a.activity.ToolCalls++
		a.activity.LastTool = toolName(projection.ToolName)
		a.report(now)
		return nil
	}
	if a.lastCall.IsZero() || now.Sub(a.lastCall) >= activityInterval {
		a.report(now)
	}
	return nil
}

func (a *activityAccumulator) report(now time.Time) {
	if a.observe != nil {
		a.observe(a.workerID, a.activity)
	}
	a.lastCall = now
}
