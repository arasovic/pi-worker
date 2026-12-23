package bgtest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
)

const modelState = `{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"medium","isStreaming":false}`

// HoldMS is how long InFlight holds a worker before it settles: far above what
// reading the run's state takes, so a test reads it while it is running.
const HoldMS = 2000

// UseFakePi points the fake Pi at sc for this test and returns the path of the
// log it writes its requests to. A nil script writes no script file.
func UseFakePi(t *testing.T, sc *script.Script) string {
	t.Helper()
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "script.json")
	if sc != nil {
		if sc.Triggers == nil {
			sc.Triggers = make(map[string][]script.Step)
		}
		if _, ok := sc.Triggers["get_state"]; !ok && len(sc.TriggerSequences["get_state"]) == 0 {
			sc.Triggers["get_state"] = respond(modelState)
		}
		data, err := json.Marshal(sc)
		if err != nil {
			t.Fatalf("marshal script: %v", err)
		}
		if err := os.WriteFile(scriptPath, data, 0o600); err != nil {
			t.Fatalf("write script: %v", err)
		}
	}
	logPath := filepath.Join(dir, "requests.log")
	t.Setenv("FAKEPI_SCRIPT", scriptPath)
	t.Setenv("FAKEPI_LOG", logPath)
	t.Setenv("FAKEPI_SEQUENCE_STATE", filepath.Join(dir, "sequence-state.json"))
	return logPath
}

// HappyPath is a whole worker lifecycle that answers finalText.
func HappyPath(finalText string) *script.Script {
	s := handshake()
	s.Triggers["prompt"] = append(s.Triggers["prompt"],
		event(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"The answer is 42."}]}}`),
		event(`{"type":"turn_end","message":{},"toolResults":[]}`),
		event(`{"type":"agent_end","messages":[],"willRetry":false}`),
		event(`{"type":"agent_settled"}`),
	)
	s.Triggers["get_last_assistant_text"] = respond(`{"text":"` + finalText + `"}`)
	return s
}

// StuckPath accepts the prompt and then never settles, so the run stays in
// flight until it is cancelled or times out.
func StuckPath() *script.Script { return handshake() }

// InFlight is HappyPath with the answer held back for HoldMS.
func InFlight(finalText string) *script.Script {
	s := HappyPath(finalText)
	prompt := s.Triggers["prompt"]
	held := append([]script.Step{}, prompt[0], prompt[1])
	held = append(held, script.Step{SleepMS: HoldMS, Event: json.RawMessage(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"held"}]}}`)})
	s.Triggers["prompt"] = append(held, prompt[3:]...)
	return s
}

// RequestLog returns the types of the requests in the fake Pi log, in order. A
// missing log is empty.
func RequestLog(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var types []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var req struct {
			Type string `json:"type"`
		}
		if line != "" && json.Unmarshal([]byte(line), &req) == nil {
			types = append(types, req.Type)
		}
	}
	return types
}

// WaitRequestLog waits until the fake Pi log holds at least min requests.
func WaitRequestLog(t *testing.T, path string, min int) []string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		types := RequestLog(path)
		if len(types) >= min {
			return types
		}
		if time.Now().After(deadline) {
			t.Fatalf("request log %s has %d entries, want %d: %v", path, len(types), min, types)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// handshake answers the startup requests and accepts the prompt.
func handshake() *script.Script {
	return &script.Script{Triggers: map[string][]script.Step{
		"get_available_models": respond(`{"models":[{"provider":"acme","id":"m-1"}]}`),
		"set_model":            respond(`{"provider":"acme","id":"m-1"}`),
		"get_state":            respond(modelState),
		"prompt": {
			{Response: &script.Response{Success: true}},
			event(`{"type":"agent_start"}`),
		},
	}}
}

func respond(data string) []script.Step {
	return []script.Step{{Response: &script.Response{Success: true, Data: json.RawMessage(data)}}}
}

func event(data string) script.Step {
	return script.Step{Event: json.RawMessage(data)}
}
