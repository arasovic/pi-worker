package pi

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/arasovic/pi-worker/internal/piversion"
	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
)

const (
	catalogRequest = "get_available_models"
	levelsRequests = handshakeRequests + " get_available_thinking_levels"
	changeRequests = levelsRequests + " set_thinking_level get_state"
)

func TestWorkerHandshakeFailureSendsNoPrompt(t *testing.T) {
	absent := func(model string) string {
		return `model "` + model + `" is not in the available catalog; no fallback attempted`
	}
	exit := script.Step{Exit: true}
	levels := reply(`{"levels":["medium","max"]}`)
	tests := []struct {
		name     string
		model    string
		level    ThinkingLevel
		on       map[string]script.Step
		states   []string // successive get_state levels
		status   Status
		want     string
		attempt  string // the requests of one attempt
		attempts int
	}{
		{
			name:   "another model is active",
			on:     map[string]script.Step{"get_state": reply(`{"model":{"provider":"acme","id":"m-2"},"thinkingLevel":"medium"}`)},
			status: StatusError, want: "protocol error: get_state confirmed a different active model",
			attempt: handshakeRequests, attempts: 1,
		},
		{
			name: "thinking level not confirmed", level: ThinkingMax,
			on:     map[string]script.Step{"get_available_thinking_levels": levels},
			states: []string{"medium", "high"},
			status: StatusError, want: "protocol error: get_state did not confirm requested thinking level",
			attempt: changeRequests, attempts: 1,
		},
		{
			name: "rejected change altered the default", level: ThinkingMax,
			on: map[string]script.Step{
				"get_available_thinking_levels": levels,
				"set_thinking_level":            replyError("SECRET-REJECTION"),
			},
			states: []string{"medium", "high"},
			status: StatusError, want: "protocol error: rejected thinking change did not preserve Pi default",
			attempt: changeRequests, attempts: 1,
		},
		{
			name: "thinking levels rejected", level: ThinkingMax,
			on:     map[string]script.Step{"get_available_thinking_levels": replyError("no levels")},
			status: StatusUnavailable, want: "pi not ready: get_available_thinking_levels: no levels",
			attempt: levelsRequests, attempts: 3,
		},
		{
			name: "unknown thinking level listed", level: ThinkingMax,
			on:     map[string]script.Step{"get_available_thinking_levels": reply(`{"levels":["ultra"]}`)},
			status: StatusError, want: "protocol error: thinking level 0 is unknown",
			attempt: levelsRequests, attempts: 3,
		},
		{
			name:   "model not in the catalog",
			on:     map[string]script.Step{catalogRequest: reply(`{"models":[{"provider":"other","id":"x"}]}`)},
			status: StatusUnavailable, want: absent("acme/m-1"),
			attempt: catalogRequest, attempts: 1,
		},
		{
			name:   "empty catalog",
			on:     map[string]script.Step{catalogRequest: reply(`{"models":[]}`)},
			status: StatusUnavailable, want: absent("acme/m-1"),
			attempt: catalogRequest, attempts: 1,
		},
		{
			// A colon is part of the id, so this is a catalog answer and not
			// a complaint about the name.
			name: "colon id not in the catalog", model: "acme/m-1:free",
			status: StatusUnavailable, want: absent("acme/m-1:free"),
			attempt: catalogRequest, attempts: 1,
		},
		{
			name:   "catalog without data",
			on:     map[string]script.Step{catalogRequest: reply("")},
			status: StatusError, want: "protocol error: get_available_models data must be an object with a models array",
			attempt: catalogRequest, attempts: 3,
		},
		{
			name:   "catalog rejected",
			on:     map[string]script.Step{catalogRequest: replyError("authentication required")},
			status: StatusUnavailable, want: "pi not ready: get_available_models: authentication required",
			attempt: catalogRequest, attempts: 3,
		},
		{
			name:   "model rejected",
			on:     map[string]script.Step{"set_model": replyError("provider not configured")},
			status: StatusUnavailable, want: "pi not ready: set_model: provider not configured",
			attempt: catalogRequest + " set_model", attempts: 3,
		},
		{
			name:    "pi exits before the catalog",
			on:      map[string]script.Step{catalogRequest: exit},
			status:  StatusUnavailable,
			want:    "pi not ready: pi exited before returning the model catalog; verify Pi " + piversion.VerifiedVersion + " compatibility and provider login",
			attempt: catalogRequest, attempts: 3,
		},
		{
			name:   "pi exits during model activation",
			on:     map[string]script.Step{"set_model": exit},
			status: StatusError, want: "worker failure: pi rpc stream failed",
			attempt: catalogRequest + " set_model", attempts: 3,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scripted := answerScript("must not be returned")
			for request, step := range tt.on {
				scripted.Triggers[request] = []script.Step{step}
			}
			for _, level := range tt.states {
				scripted.TriggerSequences["get_state"] = append(scripted.TriggerSequences["get_state"], []script.Step{stateReply(level)})
			}

			result, requests := runScripted(t, context.Background(), New(fakePiBin), scripted, WorkerRequest{Model: tt.model, ThinkingLevel: tt.level})

			if result.Status != tt.status || result.Error != tt.want {
				t.Errorf("result = (%q, %q), want (%q, %q)", result.Status, result.Error, tt.status, tt.want)
			}
			if result.ThinkingFallback || result.Warning != "" {
				t.Errorf("fallback = %v, warning = %q, want neither", result.ThinkingFallback, result.Warning)
			}
			if want := strings.TrimSpace(strings.Repeat(tt.attempt+" ", tt.attempts)); requests != want {
				t.Errorf("requests = %q, want %q", requests, want)
			}
		})
	}
}

func TestWorkerPromptRejectionFailsTheTaskWithoutRetry(t *testing.T) {
	scripted := answerScript("unused")
	scripted.TriggerSequences["get_state"] = [][]script.Step{{stateReply("medium")}, {stateReply("max")}}
	scripted.Triggers["get_available_thinking_levels"] = []script.Step{reply(`{"levels":["medium","max"]}`)}
	scripted.Triggers["prompt"] = []script.Step{replyError("prompt rejected")}
	var out bytes.Buffer

	result, requests := runScripted(t, context.Background(), New(fakePiBin), scripted,
		WorkerRequest{ThinkingLevel: ThinkingMax, Debug: NewDebugSink(&out)})

	want := WorkerResult{
		Status: StatusFailed, Model: "acme/m-1", Error: "task failed: prompt: prompt rejected",
		RequestedThinkingLevel: ThinkingMax, ThinkingLevel: ThinkingMax,
	}
	if !reflect.DeepEqual(result, want) {
		t.Errorf("result = %#v, want %#v", result, want)
	}
	if wantRequests := changeRequests + " prompt"; requests != wantRequests {
		t.Errorf("requests = %q, want %q", requests, wantRequests)
	}
	bodies := debugBodies(t, out.String())
	tail := bodies[len(bodies)-2:]
	if !strings.HasPrefix(tail[0], "worker=1 rpc=prompt status=failed duration=") || !strings.HasPrefix(tail[1], "worker=1 status=failed total=") {
		t.Errorf("last lines = %q, want the failed prompt and the failed run", tail)
	}
	if strings.Contains(out.String(), "id=r") {
		t.Errorf("debug output carries a request id:\n%s", out.String())
	}
}

func TestWorkerAppliesTheRequestedThinkingLevel(t *testing.T) {
	const (
		nearest  = "requested thinking=max unavailable; continuing with nearest available thinking=xhigh"
		above    = "requested thinking=minimal unavailable; continuing with nearest available thinking=low"
		kept     = "requested thinking=max unavailable; continuing with Pi default thinking=medium"
		rejected = "requested thinking=max rejected; continuing with Pi default thinking=medium"
	)
	tests := []struct {
		name      string
		requested ThinkingLevel
		levels    string
		states    [2]string // before and after a change
		reject    bool
		want      ThinkingLevel
		warning   string
		change    bool // a set_thinking_level is sent
	}{
		{"listed", ThinkingMax, `"off","medium","max"`, [2]string{"medium", "max"}, false, ThinkingMax, "", true},
		{"nearest below", ThinkingMax, `"low","medium","high","xhigh"`, [2]string{"medium", "xhigh"}, false, ThinkingXHigh, nearest, true},
		{"nearest below wins over above", ThinkingXHigh, `"max","high"`, [2]string{"medium", "high"}, false, ThinkingHigh,
			"requested thinking=xhigh unavailable; continuing with nearest available thinking=high", true},
		{"nearest above", ThinkingMinimal, `"high","low"`, [2]string{"high", "low"}, false, ThinkingLow, above, true},
		{"nearest is the default", ThinkingMax, `"off","medium"`, [2]string{"medium"}, false, ThinkingMedium, kept, false},
		{"none listed", ThinkingMax, "", [2]string{"medium"}, false, ThinkingMedium, kept, false},
		{"listed but rejected", ThinkingMax, `"medium","max"`, [2]string{"medium", "medium"}, true, ThinkingMedium, rejected, true},
		{"nearest rejected", ThinkingMax, `"medium","xhigh"`, [2]string{"medium", "medium"}, true, ThinkingMedium, kept, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scripted := answerScript("done")
			scripted.TriggerSequences["get_state"] = [][]script.Step{{stateReply(tt.states[0])}, {stateReply(tt.states[1])}}
			scripted.Triggers["get_available_thinking_levels"] = []script.Step{reply(`{"levels":[` + tt.levels + `]}`)}
			if tt.reject {
				scripted.Triggers["set_thinking_level"] = []script.Step{replyError("SECRET-REJECTION")}
			}
			var out bytes.Buffer

			result, requests := runScripted(t, context.Background(), New(fakePiBin), scripted,
				WorkerRequest{ThinkingLevel: tt.requested, Debug: NewDebugSink(&out)})

			fallback := tt.warning != ""
			want := WorkerResult{
				Status: StatusCompleted, Model: "acme/m-1", Explanation: "done",
				RequestedThinkingLevel: tt.requested, ThinkingLevel: tt.want, ThinkingFallback: fallback, Warning: tt.warning,
			}
			if !reflect.DeepEqual(result, want) {
				t.Errorf("result = %#v, want %#v", result, want)
			}
			wantRequests := levelsRequests
			if tt.change {
				wantRequests = changeRequests
			}
			wantRequests += " prompt get_last_assistant_text"
			if requests != wantRequests {
				t.Errorf("requests = %q, want %q", requests, wantRequests)
			}
			confirmed := "phase=thinking-confirmed thinking-effective=" + string(tt.want)
			if fallback {
				confirmed += " thinking-fallback=true"
			}
			for _, line := range []string{"thinking-requested=" + string(tt.requested) + "\n", confirmed + "\n"} {
				if !strings.Contains(out.String(), line) {
					t.Errorf("debug output lacks %q:\n%s", line, out.String())
				}
			}
			if strings.Contains(out.String(), "SECRET") || strings.Contains(out.String(), "requested thinking=") {
				t.Errorf("debug output carries the rejection or the warning:\n%s", out.String())
			}
		})
	}
}

func TestWorkerRetriesATransientStartupInAFreshProcess(t *testing.T) {
	scripted := answerScript("retry answer")
	scripted.TriggerSequences["get_available_models"] = [][]script.Step{
		{replyError("temporary catalog outage")},
		scripted.Triggers["get_available_models"],
	}
	scripted.Triggers["get_available_thinking_levels"] = []script.Step{reply(`{"levels":["off","medium"]}`)}
	var pids []int

	result, requests := runScripted(t, context.Background(), New(fakePiBin), scripted, WorkerRequest{
		ThinkingLevel:  ThinkingMax,
		OnProcessStart: func(_, pid int) { pids = append(pids, pid) },
	})

	want := WorkerResult{
		Status: StatusCompleted, Model: "acme/m-1", Explanation: "retry answer",
		RequestedThinkingLevel: ThinkingMax, ThinkingLevel: ThinkingMedium, ThinkingFallback: true,
		Warning: "startup succeeded on attempt 2/3 after unavailable startup failure; " +
			"requested thinking=max unavailable; continuing with Pi default thinking=medium",
	}
	if !reflect.DeepEqual(result, want) {
		t.Errorf("result = %#v, want %#v", result, want)
	}
	wantRequests := catalogRequest + " " + levelsRequests + " prompt get_last_assistant_text"
	if requests != wantRequests {
		t.Errorf("requests = %q, want %q", requests, wantRequests)
	}
	if len(pids) != 2 || pids[0] == 0 || pids[1] == 0 || pids[0] == pids[1] {
		t.Errorf("process starts = %v, want two different processes", pids)
	}
}
