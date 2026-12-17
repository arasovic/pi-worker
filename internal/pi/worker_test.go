package pi

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
)

// happyPathScript drives fakepi through the full worker lifecycle.
func happyPathScript(finalText string) *script.Script {
	return &script.Script{Triggers: map[string][]script.Step{
		"get_available_models": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[{"provider":"acme","id":"m-1"}]}`)}},
		},
		"set_model": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"provider":"acme","id":"m-1"}`)}},
		},
		"get_state": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"medium","isStreaming":false}`)}},
		},
		"prompt": {
			{Response: &script.Response{Success: true}},
			{Event: json.RawMessage(`{"type":"agent_start"}`)},
			{Event: json.RawMessage(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"The answer is 42."}]}}`)},
			{Event: json.RawMessage(`{"type":"turn_end","message":{},"toolResults":[]}`)},
			{Event: json.RawMessage(`{"type":"agent_end","messages":[],"willRetry":false}`)},
			{Event: json.RawMessage(`{"type":"agent_settled"}`)},
		},
		"get_last_assistant_text": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"text":"` + finalText + `"}`)}},
		},
	}}
}

func countStrings(values []string, want string) int {
	n := 0
	for _, value := range values {
		if value == want {
			n++
		}
	}
	return n
}

// warmFakePiOnce makes the first test to need it pay the one-time operating
// system launch cost for the freshly built fakepi binary: measured at ~250ms
// for the first launch versus ~9ms for later launches. It runs one no-op
// fakepi process to completion, so later timed process starts in the same test
// binary are fast and the only latency they see is the scripted work.
var warmFakePiOnce sync.Once

func warmFakePi(t *testing.T) {
	t.Helper()
	warmFakePiOnce.Do(func() {
		cmd := exec.Command(fakePiBin, "--mode", "rpc", "--tools", "none")
		cmd.Stdin = strings.NewReader("")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("warm fakepi: %v: %s", err, out)
		}
	})
}

func TestWorkerIDZeroDefaultsToOne(t *testing.T) {
	// Direct callers leave the identity zero; it must label worker 1. The
	// controller passes explicit identities 1..N through unchanged.
	for id, want := range map[int]int{0: 1, -3: 1, 1: 1, 2: 2, 3: 3} {
		if got := workerID(id); got != want {
			t.Fatalf("workerID(%d) = %d, want %d", id, got, want)
		}
	}
}

func TestWorkerDebugHeartbeatCoversSlowSetupAndStopsBeforeFinalStatus(t *testing.T) {
	scriptConfig := happyPathScript("slow setup answer")
	scriptConfig.Triggers["get_available_models"] = []script.Step{
		{SleepMS: 250},
		{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[{"provider":"acme","id":"m-1"}]}`)}},
	}
	requestLog := setupFakePiEnv(t, scriptConfig)

	clock := &fakeClock{t: time.Unix(0, 0)}
	writes := make(chan string, 32)
	writer := &notifyingWriter{writes: writes}
	sink := newDebugSinkWithClock(writer, clock.t, clock.now)
	timerReady := make(chan *deterministicHeartbeatTimer, 1)
	timer := &deterministicHeartbeatTimer{
		ticks:  make(chan time.Time, 4),
		resets: make(chan time.Duration, 32),
		stops:  make(chan struct{}, 1),
	}
	sink.newHeartbeatTimer = func(time.Duration) debugTimer {
		timerReady <- timer
		return timer
	}

	done := make(chan WorkerResult, 1)
	go func() {
		done <- New(fakePiBin).Run(context.Background(), WorkerRequest{
			Model:     "acme/m-1",
			Prompt:    "go",
			Workspace: t.TempDir(),
			Debug:     sink,
		})
	}()

	select {
	case <-timerReady:
	case <-time.After(time.Second):
		t.Fatal("lifecycle heartbeat did not start after process start")
	}
	_ = waitRequestLog(t, requestLog, 1)
	// The heartbeat reports only when a full interval of fake time has
	// passed with no visible worker line. The worker runs on the real
	// scheduler, so it can log a line (rpc completions, phases, prompt
	// events) at the same fake instant as our tick but before the loop
	// reads lastActivity; the loop then consumes that tick without
	// reporting and re-arms the timer for the remainder. The loop
	// publishes every re-arm on the timer reset channel, so drive the
	// heartbeat exactly like its own timer: advance the clock by one
	// interval, tick, and whenever the loop re-arms without a line,
	// advance again and retry, until it observes a genuinely silent
	// interval. A tick dropped to recent activity is therefore never the
	// last one.
	clock.advance(debugHeartbeatInterval)
	foundHeartbeat := false
	deadline := time.After(time.Second)
	for !foundHeartbeat {
		select {
		case timer.ticks <- clock.now():
		default:
			// The loop is behind on ticks it has not consumed yet; those
			// will produce the report, so do not pile more into the buffer.
		}
		select {
		case line := <-writes:
			if strings.Contains(line, "phase=waiting-for-pi") {
				foundHeartbeat = true
			}
		case <-timer.resets:
			clock.advance(debugHeartbeatInterval)
		case <-deadline:
			t.Fatal("no lifecycle heartbeat during slow setup RPC")
		}
	}

	result := <-done
	// The heartbeat must have been emitted during the slow setup, before
	// the prompt request: the first waiting-for-pi line must precede the
	// prompt RPC's first line in the sink's serialized debug output.
	// Checking the request log in flight races the worker's real-time
	// progress against this goroutine's read; buffer order under the
	// sink's write lock is authoritative and cannot flake on scheduling.
	allBodies := debugBodies(t, writer.buf.String())
	firstHeartbeat := slices.IndexFunc(allBodies, func(body string) bool {
		return strings.Contains(body, "phase=waiting-for-pi")
	})
	firstPrompt := slices.IndexFunc(allBodies, func(body string) bool {
		return strings.Contains(body, "rpc=prompt")
	})
	if firstHeartbeat < 0 {
		t.Fatalf("no lifecycle heartbeat during slow setup RPC")
	}
	if firstPrompt >= 0 && firstHeartbeat >= firstPrompt {
		t.Fatalf("heartbeat arrived after prompt instead of during setup: heartbeat at line %d, prompt at line %d (of %d)", firstHeartbeat, firstPrompt, len(allBodies))
	}
	if result.Status != StatusCompleted {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
	bodies := debugBodies(t, writer.buf.String())
	if !strings.HasPrefix(bodies[len(bodies)-1], "worker=1 status=completed total=") {
		t.Fatalf("final status was not the last debug line: %q", bodies[len(bodies)-1])
	}
	before := len(bodies)
	for {
		select {
		case <-writes:
		default:
			goto drained
		}
	}

drained:
	clock.advance(debugHeartbeatInterval)
	select {
	case timer.ticks <- clock.now():
	default:
		// The heartbeat loop is stopped and joined by now; the tick is
		// only a probe that it emits nothing, so a full tick buffer must
		// not wedge the test.
	}
	select {
	case line := <-writes:
		t.Fatalf("debug line emitted after final status: %q", line)
	case <-time.After(50 * time.Millisecond):
	}
	if got := len(debugBodies(t, writer.buf.String())); got != before {
		t.Fatalf("debug output changed after final status: %d lines, want %d", got, before)
	}
}

func TestWorkerDebugLinesCarryRequestedIdentity(t *testing.T) {
	// The worker identity in the request labels every debug line; it is
	// operational metadata only and never appears in results.
	setupFakePiEnv(t, happyPathScript("identity answer"))
	var debugOut bytes.Buffer
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
		WorkerID:  2,
		Debug:     NewDebugSink(&debugOut),
	})
	if result.Status != StatusCompleted {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
	out := debugOut.String()
	if !strings.Contains(out, "worker=2 phase=starting provider=acme model=m-1") {
		t.Fatalf("debug missing identity-2 starting line:\n%s", out)
	}
	if !strings.Contains(out, "worker=2 status=completed total=") {
		t.Fatalf("debug missing identity-2 completion line:\n%s", out)
	}
	if strings.Contains(out, "worker=1 ") {
		t.Fatalf("identity-2 run emitted worker=1 lines:\n%s", out)
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.Count(line, "worker=") != 1 {
			t.Fatalf("line %q carries %d worker labels", line, strings.Count(line, "worker="))
		}
	}
}

func TestWorkerCompletesAndRetrievesFinalText(t *testing.T) {
	logPath := setupFakePiEnv(t, happyPathScript("The answer is 42."))
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "solve it",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusCompleted {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
	if result.Model != "acme/m-1" {
		t.Fatalf("model = %q", result.Model)
	}
	if result.Explanation != "The answer is 42." {
		t.Fatalf("explanation = %q", result.Explanation)
	}
	if result.Error != "" {
		t.Fatalf("error = %q", result.Error)
	}

	types := waitRequestLog(t, logPath, 5)
	want := []string{"get_available_models", "set_model", "get_state", "prompt", "get_last_assistant_text"}
	if !slices.Equal(types, want) {
		t.Fatalf("request log = %v, want %v", types, want)
	}
	if slices.Contains(types, "bash") {
		t.Fatalf("worker emitted a direct rpc bash request")
	}
}

func TestWorkerOmittedThinkingReportsConfirmedDefault(t *testing.T) {
	logPath := setupFakePiEnv(t, happyPathScript("default answer"))
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusCompleted || result.ThinkingLevel != ThinkingMedium {
		t.Fatalf("result = %#v, want completed medium", result)
	}
	if result.RequestedThinkingLevel != "" || result.ThinkingFallback || result.Warning != "" {
		t.Fatalf("omitted thinking metadata = %#v", result)
	}
	want := []string{"get_available_models", "set_model", "get_state", "prompt", "get_last_assistant_text"}
	if got := waitRequestLog(t, logPath, len(want)); !slices.Equal(got, want) {
		t.Fatalf("request log = %v, want %v", got, want)
	}
}

func TestWorkerRejectsMismatchedActiveModelConfirmation(t *testing.T) {
	scriptConfig := happyPathScript("must not be returned")
	scriptConfig.Triggers["get_state"] = []script.Step{{Response: &script.Response{
		Success: true,
		Data:    json.RawMessage(`{"model":{"provider":"acme","id":"m-2"},"thinkingLevel":"medium"}`),
	}}}
	logPath := setupFakePiEnv(t, scriptConfig)

	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusError || result.Error != "protocol error: get_state confirmed a different active model" {
		t.Fatalf("result = %#v, want exact active-model confirmation protocol error", result)
	}
	types := waitRequestLog(t, logPath, 3)
	if slices.Contains(types, "prompt") {
		t.Fatalf("request log = %v; mismatched active model must stop before prompt", types)
	}
}

func TestWorkerExplicitThinkingAppliesAndConfirms(t *testing.T) {
	scriptConfig := happyPathScript("max answer")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"get_state": {
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"medium"}`)}}},
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"max"}`)}}},
		},
	}
	scriptConfig.Triggers["get_available_thinking_levels"] = []script.Step{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"levels":["off","medium","max"]}`)}}}
	scriptConfig.Triggers["set_thinking_level"] = []script.Step{{Response: &script.Response{Success: true}}}
	logPath := setupFakePiEnv(t, scriptConfig)

	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:         "acme/m-1",
		ThinkingLevel: ThinkingMax,
		Prompt:        "go",
		Workspace:     t.TempDir(),
	})

	if result.Status != StatusCompleted || result.RequestedThinkingLevel != ThinkingMax || result.ThinkingLevel != ThinkingMax {
		t.Fatalf("result = %#v, want completed explicit max", result)
	}
	if result.ThinkingFallback || result.Warning != "" {
		t.Fatalf("explicit max unexpectedly fell back: %#v", result)
	}
	want := []string{"get_available_models", "set_model", "get_state", "get_available_thinking_levels", "set_thinking_level", "get_state", "prompt", "get_last_assistant_text"}
	if got := waitRequestLog(t, logPath, len(want)); !slices.Equal(got, want) {
		t.Fatalf("request log = %v, want %v", got, want)
	}
}

func TestWorkerThinkingUnavailableFallsBackToConfirmedDefault(t *testing.T) {
	scriptConfig := happyPathScript("fallback answer")
	scriptConfig.Triggers["get_available_thinking_levels"] = []script.Step{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"levels":["off","medium"]}`)}}}
	logPath := setupFakePiEnv(t, scriptConfig)

	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:         "acme/m-1",
		ThinkingLevel: ThinkingMax,
		Prompt:        "go",
		Workspace:     t.TempDir(),
	})

	if result.Status != StatusCompleted || result.ThinkingLevel != ThinkingMedium || !result.ThinkingFallback {
		t.Fatalf("result = %#v, want completed fallback to medium", result)
	}
	wantWarning := "requested thinking=max unavailable; continuing with Pi default thinking=medium"
	if result.Warning != wantWarning {
		t.Fatalf("warning = %q, want %q", result.Warning, wantWarning)
	}
	want := []string{"get_available_models", "set_model", "get_state", "get_available_thinking_levels", "prompt", "get_last_assistant_text"}
	if got := waitRequestLog(t, logPath, len(want)); !slices.Equal(got, want) {
		t.Fatalf("request log = %v, want %v", got, want)
	}
}

func TestWorkerThinkingFallbackUsesNearestListedLevel(t *testing.T) {
	scriptConfig := happyPathScript("nearest answer")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"get_state": {
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"medium"}`)}}},
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"xhigh"}`)}}},
		},
	}
	scriptConfig.Triggers["get_available_thinking_levels"] = []script.Step{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"levels":["low","medium","high","xhigh"]}`)}}}
	scriptConfig.Triggers["set_thinking_level"] = []script.Step{{Response: &script.Response{Success: true}}}
	logPath := setupFakePiEnv(t, scriptConfig)

	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:         "acme/m-1",
		ThinkingLevel: ThinkingMax,
		Prompt:        "go",
		Workspace:     t.TempDir(),
	})

	if result.Status != StatusCompleted || result.ThinkingLevel != ThinkingXHigh || !result.ThinkingFallback {
		t.Fatalf("result = %#v, want completed fallback to xhigh", result)
	}
	wantWarning := "requested thinking=max unavailable; continuing with nearest available thinking=xhigh"
	if result.Warning != wantWarning {
		t.Fatalf("warning = %q, want %q", result.Warning, wantWarning)
	}
	want := []string{"get_available_models", "set_model", "get_state", "get_available_thinking_levels", "set_thinking_level", "get_state", "prompt", "get_last_assistant_text"}
	got := waitRequestLog(t, logPath, len(want))
	if !slices.Equal(got, want) {
		t.Fatalf("request log = %v, want %v", got, want)
	}
	if n := countStrings(got, "set_thinking_level"); n != 1 {
		t.Fatalf("request log = %v, want exactly one set_thinking_level", got)
	}
}

func TestWorkerThinkingFallbackGoesAboveWhenNothingBelow(t *testing.T) {
	scriptConfig := happyPathScript("above answer")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"get_state": {
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"high"}`)}}},
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"low"}`)}}},
		},
	}
	scriptConfig.Triggers["get_available_thinking_levels"] = []script.Step{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"levels":["high","low"]}`)}}}
	scriptConfig.Triggers["set_thinking_level"] = []script.Step{{Response: &script.Response{Success: true}}}
	logPath := setupFakePiEnv(t, scriptConfig)

	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:         "acme/m-1",
		ThinkingLevel: ThinkingMinimal,
		Prompt:        "go",
		Workspace:     t.TempDir(),
	})

	if result.Status != StatusCompleted || result.ThinkingLevel != ThinkingLow || !result.ThinkingFallback {
		t.Fatalf("result = %#v, want completed fallback to low", result)
	}
	wantWarning := "requested thinking=minimal unavailable; continuing with nearest available thinking=low"
	if result.Warning != wantWarning {
		t.Fatalf("warning = %q, want %q", result.Warning, wantWarning)
	}
	want := []string{"get_available_models", "set_model", "get_state", "get_available_thinking_levels", "set_thinking_level", "get_state", "prompt", "get_last_assistant_text"}
	if got := waitRequestLog(t, logPath, len(want)); !slices.Equal(got, want) {
		t.Fatalf("request log = %v, want %v", got, want)
	}
}

func TestWorkerThinkingFallbackRejectionKeepsPiDefault(t *testing.T) {
	scriptConfig := happyPathScript("rejected fallback answer")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"get_state": {
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"medium"}`)}}},
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"medium"}`)}}},
		},
	}
	scriptConfig.Triggers["get_available_thinking_levels"] = []script.Step{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"levels":["medium","xhigh"]}`)}}}
	scriptConfig.Triggers["set_thinking_level"] = []script.Step{{Response: &script.Response{Success: false, Error: "SECRET-FALLBACK-REJECTION"}}}
	logPath := setupFakePiEnv(t, scriptConfig)

	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:         "acme/m-1",
		ThinkingLevel: ThinkingMax,
		Prompt:        "go",
		Workspace:     t.TempDir(),
	})

	if result.Status != StatusCompleted || result.ThinkingLevel != ThinkingMedium || !result.ThinkingFallback {
		t.Fatalf("result = %#v, want completed fallback to Pi default medium", result)
	}
	if strings.Contains(result.Warning+result.Error, "SECRET-FALLBACK-REJECTION") {
		t.Fatalf("result leaked upstream rejection: %#v", result)
	}
	wantWarning := "requested thinking=max unavailable; continuing with Pi default thinking=medium"
	if result.Warning != wantWarning {
		t.Fatalf("warning = %q, want %q", result.Warning, wantWarning)
	}
	want := []string{"get_available_models", "set_model", "get_state", "get_available_thinking_levels", "set_thinking_level", "get_state", "prompt", "get_last_assistant_text"}
	if got := waitRequestLog(t, logPath, len(want)); !slices.Equal(got, want) {
		t.Fatalf("request log = %v, want %v", got, want)
	}
}

func TestWorkerThinkingRejectionFallsBackOnlyWhenDefaultUnchanged(t *testing.T) {
	tests := []struct {
		name       string
		finalLevel string
		wantStatus string
		wantPrompt bool
	}{
		{name: "unchanged default", finalLevel: "medium", wantStatus: StatusCompleted, wantPrompt: true},
		{name: "changed after rejection", finalLevel: "high", wantStatus: StatusError, wantPrompt: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			scriptConfig := happyPathScript("answer")
			scriptConfig.TriggerSequences = map[string][][]script.Step{
				"get_state": {
					{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"medium"}`)}}},
					{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"` + test.finalLevel + `"}`)}}},
				},
			}
			scriptConfig.Triggers["get_available_thinking_levels"] = []script.Step{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"levels":["medium","max"]}`)}}}
			scriptConfig.Triggers["set_thinking_level"] = []script.Step{{Response: &script.Response{Success: false, Error: "SECRET-REJECTION"}}}
			logPath := setupFakePiEnv(t, scriptConfig)

			result := New(fakePiBin).Run(context.Background(), WorkerRequest{
				Model:         "acme/m-1",
				ThinkingLevel: ThinkingMax,
				Prompt:        "go",
				Workspace:     t.TempDir(),
			})

			if result.Status != test.wantStatus {
				t.Fatalf("result = %#v, want status %q", result, test.wantStatus)
			}
			if strings.Contains(result.Warning+result.Error, "SECRET-REJECTION") {
				t.Fatalf("result leaked upstream rejection: %#v", result)
			}
			if test.wantPrompt {
				if !result.ThinkingFallback || result.ThinkingLevel != ThinkingMedium {
					t.Fatalf("result = %#v, want fallback to medium", result)
				}
			} else if result.ThinkingFallback {
				t.Fatalf("mismatched state must not be marked as fallback: %#v", result)
			}
			types := waitRequestLog(t, logPath, 6)
			if slices.Contains(types, "prompt") != test.wantPrompt {
				t.Fatalf("request log = %v, wantPrompt=%v", types, test.wantPrompt)
			}
		})
	}
}

func TestWorkerThinkingConfirmationMismatchStopsBeforePrompt(t *testing.T) {
	scriptConfig := happyPathScript("must not be returned")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"get_state": {
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"medium"}`)}}},
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"high"}`)}}},
		},
	}
	scriptConfig.Triggers["get_available_thinking_levels"] = []script.Step{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"levels":["medium","max"]}`)}}}
	scriptConfig.Triggers["set_thinking_level"] = []script.Step{{Response: &script.Response{Success: true}}}
	logPath := setupFakePiEnv(t, scriptConfig)

	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:         "acme/m-1",
		ThinkingLevel: ThinkingMax,
		Prompt:        "go",
		Workspace:     t.TempDir(),
	})

	if result.Status != StatusError || result.ThinkingFallback {
		t.Fatalf("result = %#v, want hard confirmation failure", result)
	}
	types := waitRequestLog(t, logPath, 6)
	if slices.Contains(types, "prompt") {
		t.Fatalf("request log = %v; confirmation mismatch must stop before prompt", types)
	}
}

func TestWorkerThinkingProtocolFailureDoesNotFallbackOrPrompt(t *testing.T) {
	scriptConfig := happyPathScript("must not be returned")
	scriptConfig.Triggers["get_available_thinking_levels"] = []script.Step{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"levels":["ultra"]}`)}}}
	logPath := setupFakePiEnv(t, scriptConfig)

	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:         "acme/m-1",
		ThinkingLevel: ThinkingMax,
		Prompt:        "go",
		Workspace:     t.TempDir(),
	})

	if result.Status != StatusError || result.ThinkingFallback || result.Warning != "" {
		t.Fatalf("result = %#v, want hard protocol failure", result)
	}
	types := waitRequestLog(t, logPath, 4)
	if slices.Contains(types, "prompt") {
		t.Fatalf("request log = %v; malformed thinking catalog must stop before prompt", types)
	}
}

func TestWorkerTaskFailureRetainsConfirmedThinkingMetadata(t *testing.T) {
	scriptConfig := happyPathScript("unused")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"get_state": {
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"medium"}`)}}},
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"max"}`)}}},
		},
	}
	scriptConfig.Triggers["get_available_thinking_levels"] = []script.Step{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"levels":["medium","max"]}`)}}}
	scriptConfig.Triggers["set_thinking_level"] = []script.Step{{Response: &script.Response{Success: true}}}
	scriptConfig.Triggers["prompt"] = []script.Step{{Response: &script.Response{Success: false, Error: "task rejected"}}}
	setupFakePiEnv(t, scriptConfig)

	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:         "acme/m-1",
		ThinkingLevel: ThinkingMax,
		Prompt:        "go",
		Workspace:     t.TempDir(),
	})

	if result.Status != StatusFailed || result.RequestedThinkingLevel != ThinkingMax || result.ThinkingLevel != ThinkingMax {
		t.Fatalf("result = %#v, want failed task with confirmed max metadata", result)
	}
}

func TestWorkerRetriesTransientPrePromptFailuresThenSucceeds(t *testing.T) {
	scriptConfig := happyPathScript("retry answer")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"get_available_models": {
			{{Response: &script.Response{Success: false, Error: "temporary catalog outage"}}},
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[{"provider":"acme","id":"m-1"}]}`)}}},
		},
	}
	logPath := setupFakePiEnv(t, scriptConfig)

	var starts []int
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
		OnProcessStart: func(workerID int, pid int) {
			starts = append(starts, pid)
		},
	})

	if result.Status != StatusCompleted {
		t.Fatalf("result = %#v, want completed after retry", result)
	}
	if result.Explanation != "retry answer" {
		t.Fatalf("explanation = %q", result.Explanation)
	}
	if len(starts) != 2 || starts[0] == 0 || starts[1] == 0 {
		t.Fatalf("process starts = %v, want exactly two started processes", starts)
	}
	if starts[0] == starts[1] {
		t.Fatalf("process starts reused the same pid: %v", starts)
	}
	types := waitRequestLog(t, logPath, 6)
	if got := countStrings(types, "prompt"); got != 1 {
		t.Fatalf("request log = %v, want exactly one prompt", types)
	}
	if got := countStrings(types, "get_available_models"); got != 2 {
		t.Fatalf("request log = %v, want two catalog requests", types)
	}
	if result.Warning != "startup succeeded on attempt 2/3 after unavailable startup failure" {
		t.Fatalf("warning = %q, want retry warning", result.Warning)
	}
}

func TestWorkerCombinesRetryAndThinkingFallbackWarningsInStableOrder(t *testing.T) {
	scriptConfig := happyPathScript("fallback answer")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"get_available_models": {
			{{Response: &script.Response{Success: false, Error: "temporary catalog outage"}}},
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[{"provider":"acme","id":"m-1"}]}`)}}},
		},
	}
	scriptConfig.Triggers["get_available_thinking_levels"] = []script.Step{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"levels":["off","medium"]}`)}}}
	logPath := setupFakePiEnv(t, scriptConfig)

	var starts []int
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:         "acme/m-1",
		ThinkingLevel: ThinkingMax,
		Prompt:        "go",
		Workspace:     t.TempDir(),
		OnProcessStart: func(workerID int, pid int) {
			starts = append(starts, pid)
		},
	})

	if result.Status != StatusCompleted {
		t.Fatalf("result = %#v, want completed", result)
	}
	if len(starts) != 2 {
		t.Fatalf("process starts = %v, want two startup attempts", starts)
	}
	types := waitRequestLog(t, logPath, 7)
	if got := countStrings(types, "prompt"); got != 1 {
		t.Fatalf("request log = %v, want exactly one prompt", types)
	}
	if got := countStrings(types, "get_available_models"); got != 2 {
		t.Fatalf("request log = %v, want two catalog requests", types)
	}
	if !result.ThinkingFallback || result.ThinkingLevel != ThinkingMedium {
		t.Fatalf("result = %#v, want fallback to confirmed medium", result)
	}
	wantWarning := "startup succeeded on attempt 2/3 after unavailable startup failure; requested thinking=max unavailable; continuing with Pi default thinking=medium"
	if result.Warning != wantWarning {
		t.Fatalf("warning = %q, want %q", result.Warning, wantWarning)
	}
}

func TestWorkerRetriesAllAttemptsFail(t *testing.T) {
	scriptConfig := happyPathScript("unused")
	scriptConfig.Triggers["get_available_models"] = []script.Step{
		{Response: &script.Response{Success: false, Error: "temporary outage 1"}},
		{Response: &script.Response{Success: false, Error: "temporary outage 2"}},
		{Response: &script.Response{Success: false, Error: "temporary outage 3"}},
	}
	logPath := setupFakePiEnv(t, scriptConfig)
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})
	if result.Status != StatusUnavailable {
		t.Fatalf("result = %#v, want unavailable after retries", result)
	}
	if got := waitRequestLog(t, logPath, 3); countStrings(got, "get_available_models") != 3 {
		t.Fatalf("request log = %v, want three catalog attempts", got)
	}
}

func TestWorkerReturnsOriginalConstructionErrorOnFinalRetry(t *testing.T) {
	// NewProcess can fail before any child starts. The worker may retry that
	// construction failure, but the final attempt must preserve the exact
	// original error text and still classify the result as unavailable.
	workspace := t.TempDir()
	badTmpDir := filepath.Join(t.TempDir(), "missing-tmp")
	t.Setenv("TMPDIR", badTmpDir)
	_, wantErr := NewProcess(fakePiBin, workspace)
	if wantErr == nil {
		t.Fatal("NewProcess unexpectedly succeeded with a missing TMPDIR")
	}

	called := false
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: workspace,
		OnProcessStart: func(workerID int, pid int) {
			called = true
		},
	})

	if result.Status != StatusUnavailable {
		t.Fatalf("result = %#v, want unavailable after construction retries", result)
	}
	if result.Error != wantErr.Error() {
		t.Fatalf("error = %q, want exact construction error %q", result.Error, wantErr.Error())
	}
	if called {
		t.Fatal("observer called for a process that never started")
	}
}

func TestWorkerDoesNotRetryDeterministicThinkingFailures(t *testing.T) {
	tests := []struct {
		name      string
		script    *script.Script
		wantCount int
	}{
		{
			name: "missing model",
			script: &script.Script{Triggers: map[string][]script.Step{
				"get_available_models": {{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[{"provider":"acme","id":"m-2"}]}`)}}},
			}},
			wantCount: 1,
		},
		{
			name: "confirmation mismatch",
			script: &script.Script{Triggers: map[string][]script.Step{
				"get_available_models":          {{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[{"provider":"acme","id":"m-1"}]}`)}}},
				"get_state":                     {{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"medium"}`)}}, {Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"high"}`)}}},
				"get_available_thinking_levels": {{Response: &script.Response{Success: true, Data: json.RawMessage(`{"levels":["medium","max"]}`)}}},
				"set_thinking_level":            {{Response: &script.Response{Success: true}}},
			}},
			wantCount: 6,
		},
		{
			name: "rejected default changed",
			script: &script.Script{Triggers: map[string][]script.Step{
				"get_available_models":          {{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[{"provider":"acme","id":"m-1"}]}`)}}},
				"get_state":                     {{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"medium"}`)}}, {Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"high"}`)}}},
				"get_available_thinking_levels": {{Response: &script.Response{Success: true, Data: json.RawMessage(`{"levels":["medium","max"]}`)}}},
				"set_thinking_level":            {{Response: &script.Response{Success: false, Error: "rejected"}}},
			}},
			wantCount: 6,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			logPath := setupFakePiEnv(t, test.script)
			result := New(fakePiBin).Run(context.Background(), WorkerRequest{Model: "acme/m-1", Prompt: "go", Workspace: t.TempDir(), ThinkingLevel: ThinkingMax})
			if result.Status == StatusCompleted {
				t.Fatalf("result = %#v, want failure", result)
			}
			types := waitRequestLog(t, logPath, test.wantCount)
			if len(types) != test.wantCount {
				t.Fatalf("request log = %v, want %d attempts", types, test.wantCount)
			}
			if test.wantCount == 1 && countStrings(types, "prompt") != 0 {
				t.Fatalf("request log = %v; deterministic thinking failure reached prompt", types)
			}
		})
	}
}

func TestWorkerDoesNotRetryPromptRejectionTaskFailureCancellationOrTimeout(t *testing.T) {
	// prompt rejection
	scriptPrompt := happyPathScript("unused")
	scriptPrompt.Triggers["prompt"] = []script.Step{{Response: &script.Response{Success: false, Error: "prompt rejected"}}}
	logPath := setupFakePiEnv(t, scriptPrompt)
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{Model: "acme/m-1", Prompt: "go", Workspace: t.TempDir()})
	if result.Status != StatusFailed {
		t.Fatalf("result = %#v", result)
	}
	if got := waitRequestLog(t, logPath, 4); countStrings(got, "prompt") != 1 || countStrings(got, "get_available_models") != 1 {
		t.Fatalf("request log = %v", got)
	}

	// cancellation before launch
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	metaPath := filepath.Join(t.TempDir(), "meta.json")
	t.Setenv("FAKEPI_META", metaPath)
	result = New(fakePiBin).Run(ctx, WorkerRequest{Model: "acme/m-1", Prompt: "go", Workspace: t.TempDir()})
	if result.Status != StatusCancelled {
		t.Fatalf("result = %#v", result)
	}
	if _, err := os.Stat(metaPath); !os.IsNotExist(err) {
		t.Fatalf("pi launched for cancelled run")
	}

	// timeout before launch
	ctx2, cancel2 := context.WithTimeout(context.Background(), 0)
	defer cancel2()
	result = New(fakePiBin).Run(ctx2, WorkerRequest{Model: "acme/m-1", Prompt: "go", Workspace: t.TempDir()})
	if result.Status != StatusTimedOut {
		t.Fatalf("result = %#v", result)
	}
}

func TestWorkerWaitsForSettledPastAgentEnd(t *testing.T) {
	script := &script.Script{Triggers: map[string][]script.Step{
		"get_available_models": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[{"provider":"acme","id":"m-1"}]}`)}},
		},
		"set_model": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"provider":"acme","id":"m-1"}`)}},
		},
		"prompt": {
			{Response: &script.Response{Success: true}},
			{Event: json.RawMessage(`{"type":"agent_end","messages":[],"willRetry":false}`)},
			{Event: json.RawMessage(`{"type":"agent_settled"}`)},
		},
		"get_last_assistant_text": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"text":"after settle"}`)}},
		},
	}}
	setupFakePiEnv(t, script)
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})
	if result.Status != StatusCompleted || result.Explanation != "after settle" {
		t.Fatalf("result = %#v", result)
	}
}

func TestWorkerModelUnavailableNeverFallsBack(t *testing.T) {
	script := &script.Script{Triggers: map[string][]script.Step{
		"get_available_models": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[{"provider":"other","id":"x"}]}`)}},
		},
	}}
	logPath := setupFakePiEnv(t, script)
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusUnavailable {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
	if !strings.Contains(result.Error, "acme/m-1") || !strings.Contains(result.Error, "no fallback") {
		t.Fatalf("error = %q", result.Error)
	}
	types := waitRequestLog(t, logPath, 1)
	if !slices.Equal(types, []string{"get_available_models"}) {
		t.Fatalf("request log = %v; worker must stop before set_model/prompt", types)
	}
}

func TestWorkerModelUnavailableIsCatalogAnswerNotNameFormatAnswer(t *testing.T) {
	// An invented name is refused by the catalog-membership check, not by
	// a name-format rule: a colon in the id is not a format error, so a
	// colon-carrying name that the catalog does not offer must fail with
	// the not-in-the-available-catalog answer (exit 3 path), never an
	// invalid-model-selector format error (exit 5 path). The name-format
	// rule accepts the shape, and the catalog is the authority.
	script := &script.Script{Triggers: map[string][]script.Step{
		"get_available_models": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[{"provider":"acme","id":"m-1"}]}`)}},
		},
	}}
	logPath := setupFakePiEnv(t, script)
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1:free",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusUnavailable {
		t.Fatalf("status = %q, want unavailable; error = %q", result.Status, result.Error)
	}
	if !strings.Contains(result.Error, "not in the available catalog") {
		t.Fatalf("error = %q, want the catalog-membership answer", result.Error)
	}
	if strings.Contains(result.Error, "invalid model selector") {
		t.Fatalf("error = %q, want no name-format answer", result.Error)
	}
	types := waitRequestLog(t, logPath, 1)
	if !slices.Equal(types, []string{"get_available_models"}) {
		t.Fatalf("request log = %v; worker must stop before set_model/prompt", types)
	}
}

func TestWorkerRunsCatalogColonIdEntry(t *testing.T) {
	// A routing-provider catalog offers "acme/m-1:free" next to
	// "acme/m-1". The name is in the catalog, so the worker must split it
	// at the first slash and request exactly the pair the catalog reports:
	// the id is opaque content, not a thinking suffix to strip or refuse.
	scriptConfig := happyPathScript("colon id answer")
	scriptConfig.Triggers["get_available_models"] = []script.Step{
		{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[{"provider":"acme","id":"m-1"},{"provider":"acme","id":"m-1:free"}]}`)}},
	}
	scriptConfig.Triggers["set_model"] = []script.Step{
		{Response: &script.Response{Success: true, Data: json.RawMessage(`{"provider":"acme","id":"m-1:free"}`)}},
	}
	scriptConfig.Triggers["get_state"] = []script.Step{
		{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1:free"},"thinkingLevel":"medium"}`)}},
	}
	logPath := setupFakePiEnv(t, scriptConfig)
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1:free",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusCompleted {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
	if result.Explanation != "colon id answer" {
		t.Fatalf("explanation = %q", result.Explanation)
	}
	if result.Model != "acme/m-1:free" {
		t.Fatalf("model = %q", result.Model)
	}
	want := []string{"get_available_models", "set_model", "get_state", "prompt", "get_last_assistant_text"}
	if got := waitRequestLog(t, logPath, len(want)); !slices.Equal(got, want) {
		t.Fatalf("request log = %v, want %v", got, want)
	}
}

func TestWorkerInvalidCatalogContainerIsProtocolError(t *testing.T) {
	// A success response with a missing data container is a protocol
	// violation (exit 9 path), not a model-unavailable/readiness failure
	// (exit 3 path).
	script := &script.Script{Triggers: map[string][]script.Step{
		"get_available_models": {
			{Response: &script.Response{Success: true}},
		},
	}}
	setupFakePiEnv(t, script)
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})
	if result.Status != StatusError {
		t.Fatalf("status = %q, want error; error = %q", result.Status, result.Error)
	}
	if !strings.Contains(result.Error, "protocol error") {
		t.Fatalf("error = %q, want protocol classification", result.Error)
	}
}

func TestWorkerExplicitEmptyCatalogIsModelUnavailable(t *testing.T) {
	// An explicitly present empty models array is a valid catalog: the
	// requested model is simply unavailable (exit 3 path), never a
	// protocol error.
	script := &script.Script{Triggers: map[string][]script.Step{
		"get_available_models": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[]}`)}},
		},
	}}
	setupFakePiEnv(t, script)
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})
	if result.Status != StatusUnavailable {
		t.Fatalf("status = %q, want unavailable; error = %q", result.Status, result.Error)
	}
	if !strings.Contains(result.Error, "not in the available catalog") {
		t.Fatalf("error = %q", result.Error)
	}
}

func TestWorkerCatalogReadinessFailure(t *testing.T) {
	script := &script.Script{Triggers: map[string][]script.Step{
		"get_available_models": {
			{Response: &script.Response{Success: false, Error: "authentication required"}},
		},
	}}
	setupFakePiEnv(t, script)
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})
	if result.Status != StatusUnavailable {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
	if !strings.Contains(result.Error, "authentication required") {
		t.Fatalf("error = %q", result.Error)
	}
}

func TestWorkerSetModelFailureIsReadiness(t *testing.T) {
	script := &script.Script{Triggers: map[string][]script.Step{
		"get_available_models": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[{"provider":"acme","id":"m-1"}]}`)}},
		},
		"set_model": {
			{Response: &script.Response{Success: false, Error: "provider not configured"}},
		},
	}}
	setupFakePiEnv(t, script)
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})
	if result.Status != StatusUnavailable {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
	if !strings.Contains(result.Error, "provider not configured") {
		t.Fatalf("error = %q", result.Error)
	}
}

func TestWorkerPromptRejectedIsTaskFailure(t *testing.T) {
	script := &script.Script{Triggers: map[string][]script.Step{
		"get_available_models": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[{"provider":"acme","id":"m-1"}]}`)}},
		},
		"set_model": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"provider":"acme","id":"m-1"}`)}},
		},
		"prompt": {
			{Response: &script.Response{Success: false, Error: "prompt rejected"}},
		},
	}}
	setupFakePiEnv(t, script)
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})
	if result.Status != StatusFailed {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
	if !strings.Contains(result.Error, "prompt rejected") {
		t.Fatalf("error = %q", result.Error)
	}
}

func TestWorkerNoFinalTextIsTaskFailure(t *testing.T) {
	// An explicit text:null means no assistant text exists; the worker
	// reports a task failure (exit 5 path), not a protocol error.

	script := &script.Script{Triggers: map[string][]script.Step{
		"get_available_models": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[{"provider":"acme","id":"m-1"}]}`)}},
		},
		"set_model": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"provider":"acme","id":"m-1"}`)}},
		},
		"prompt": {
			{Response: &script.Response{Success: true}},
			{Event: json.RawMessage(`{"type":"agent_settled"}`)},
		},
		"get_last_assistant_text": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"text":null}`)}},
		},
	}}
	setupFakePiEnv(t, script)
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})
	if result.Status != StatusFailed {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
	if !strings.Contains(result.Error, "final text") {
		t.Fatalf("error = %q", result.Error)
	}
}

func TestWorkerOmittedTextFieldIsTaskFailure(t *testing.T) {
	// Observed Pi 0.84.1 behavior: when no assistant text exists, the
	// server serializes the undefined value as an omitted text key
	// (data:{}), not as text:null. A model error that settles without
	// content must classify as a task failure (exit 5 path), never as a
	// protocol violation (exit 9 path).
	script := &script.Script{Triggers: map[string][]script.Step{
		"get_available_models": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[{"provider":"acme","id":"m-1"}]}`)}},
		},
		"set_model": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"provider":"acme","id":"m-1"}`)}},
		},
		"prompt": {
			{Response: &script.Response{Success: true}},
			{Event: json.RawMessage(`{"type":"agent_settled"}`)},
		},
		"get_last_assistant_text": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{}`)}},
		},
	}}
	setupFakePiEnv(t, script)
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})
	if result.Status != StatusFailed {
		t.Fatalf("status = %q, want failed; error = %q", result.Status, result.Error)
	}
	if !strings.Contains(result.Error, "final text") {
		t.Fatalf("error = %q", result.Error)
	}
}

// TestWorkerAssistantErrorWithTextRemainsFailed drives a settled assistant
// error that also emitted text. The text is evidence from the failed turn,
// not a final explanation, and the worker error carries Pi's own
// errorMessage verbatim.
func TestWorkerAssistantErrorWithTextRemainsFailed(t *testing.T) {
	const upstreamSecret = "UPSTREAM-ERROR-SECRET-7a2f"
	scriptConfig := happyPathScript("partial evidence")
	scriptConfig.Triggers["prompt"] = []script.Step{
		{Response: &script.Response{Success: true}},
		{Event: json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[]}}`)},
		{Event: json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"partial evidence"}}`)},
		{Event: json.RawMessage(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"partial evidence"}],"stopReason":"error","errorMessage":"` + upstreamSecret + `"}}`)},
		{Event: json.RawMessage(`{"type":"agent_end","messages":[],"willRetry":false}`)},
		{Event: json.RawMessage(`{"type":"agent_settled"}`)},
	}
	setupFakePiEnv(t, scriptConfig)
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})
	if result.Status != StatusFailed {
		t.Fatalf("status = %q, want failed; result = %#v", result.Status, result)
	}
	if want := "upstream/model turn ended with an error: " + upstreamSecret; result.Error != want {
		t.Fatalf("error = %q, want %q", result.Error, want)
	}
	if result.Explanation != "" || result.PartialExplanation != "partial evidence" {
		t.Fatalf("result = %#v, want partial evidence without final explanation", result)
	}
}

// TestWorkerErrorStopWithoutErrorMessageKeepsBaseSentence covers the empty
// case: an error stop whose assistant message carries no errorMessage yields
// the base sentence alone, with no colon and no suffix.
func TestWorkerErrorStopWithoutErrorMessageKeepsBaseSentence(t *testing.T) {
	scriptConfig := happyPathScript("partial evidence")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"prompt": {
			// The first turn error-stops with no errorMessage; the retried turn
			// settles with no newer assistant message, so the run stops after
			// one continuation attempt and reports the base sentence.
			{
				{Response: &script.Response{Success: true}},
				{Event: json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[]}}`)},
				{Event: json.RawMessage(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"partial evidence"}],"stopReason":"error"}}`)},
				{Event: json.RawMessage(`{"type":"agent_end","messages":[],"willRetry":false}`)},
				{Event: json.RawMessage(`{"type":"agent_settled"}`)},
			},
			{
				{Response: &script.Response{Success: true}},
				{Event: json.RawMessage(`{"type":"agent_settled"}`)},
			},
		},
		"get_last_assistant_text": {
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"text":"partial evidence"}`)}}},
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"text":"partial evidence"}`)}}},
		},
	}
	setupFakePiEnv(t, scriptConfig)
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})
	if result.Status != StatusFailed {
		t.Fatalf("status = %q, want failed; result = %#v", result.Status, result)
	}
	if result.Error != "upstream/model turn ended with an error" {
		t.Fatalf("error = %q, want the base sentence alone", result.Error)
	}
	if result.ContinuationAttempts != 1 {
		t.Fatalf("continuationAttempts = %d, want exactly 1", result.ContinuationAttempts)
	}
}

// errorStopTurnSteps is the scripted sequence for one turn that settles with
// the stable assistant error stop. The message carries the upstream
// errorMessage prose, which the worker reports verbatim in the failed run's
// error and never copies anywhere else.
func errorStopTurnSteps(upstreamSecret string) []script.Step {
	return []script.Step{
		{Response: &script.Response{Success: true}},
		{Event: json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[]}}`)},
		{Event: json.RawMessage(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"partial evidence"}],"stopReason":"error","errorMessage":"` + upstreamSecret + `"}}`)},
		{Event: json.RawMessage(`{"type":"agent_end","messages":[],"willRetry":false}`)},
		{Event: json.RawMessage(`{"type":"agent_settled"}`)},
	}
}

// TestWorkerContinuesAfterErrorStopThenCompletes covers the happy continuation:
// the first turn error-stops, the continuation turn completes, and the run
// reports the second turn's final text with exactly one continuation attempt
// and a warning naming it.
func TestWorkerContinuesAfterErrorStopThenCompletes(t *testing.T) {
	const upstreamSecret = "UPSTREAM-ERROR-SECRET-continue-7a2f"
	scriptConfig := happyPathScript("unused")
	// The first turn error-stops after reporting usage and text; the second
	// turn reports more usage and the final text.
	firstTurn := []script.Step{
		{Response: &script.Response{Success: true}},
		{Event: json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[]}}`)},
		{Event: json.RawMessage(`{"type":"message_update","usage":{"input":10,"output":5,"cacheRead":0,"cacheWrite":0,"totalTokens":15,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0.001}},"assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"partial evidence"}}`)},
		{Event: json.RawMessage(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"partial evidence"}],"stopReason":"error","errorMessage":"` + upstreamSecret + `"}}`)},
		{Event: json.RawMessage(`{"type":"agent_end","messages":[],"willRetry":false}`)},
		{Event: json.RawMessage(`{"type":"agent_settled"}`)},
	}
	secondTurn := []script.Step{
		{Response: &script.Response{Success: true}},
		{Event: json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[]}}`)},
		{Event: json.RawMessage(`{"type":"message_update","usage":{"input":20,"output":8,"cacheRead":0,"cacheWrite":0,"totalTokens":28,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0.002}},"assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"final answer text"}}`)},
		{Event: json.RawMessage(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"final answer text"}],"stopReason":"stop"}}`)},
		{Event: json.RawMessage(`{"type":"agent_end","messages":[],"willRetry":false}`)},
		{Event: json.RawMessage(`{"type":"agent_settled"}`)},
	}
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"prompt": {firstTurn, secondTurn},
		"get_last_assistant_text": {
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"text":"first turn text"}`)}}},
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"text":"final answer text"}`)}}},
		},
	}
	logPath := setupFakePiEnv(t, scriptConfig)

	var debugOut bytes.Buffer
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
		Debug:     NewDebugSink(&debugOut),
	})

	if result.ContinuationAttempts != 1 {
		t.Fatalf("continuationAttempts = %d, want 1", result.ContinuationAttempts)
	}
	if result.Status != StatusCompleted {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
	if result.Explanation != "final answer text" {
		t.Fatalf("explanation = %q, want the continuation turn's text", result.Explanation)
	}
	if want := continuationSucceededWarning(1); result.Warning != want {
		t.Fatalf("warning = %q, want %q", result.Warning, want)
	}
	// Usage keeps accumulating across the failed turn and the continuation.
	if result.Usage == nil || result.Usage.Input != 30 || result.Usage.Output != 13 || result.Usage.TotalTokens != 43 {
		t.Fatalf("usage = %#v, want input 30 output 13 totalTokens 43", result.Usage)
	}
	if diff := result.Usage.Cost.Total - 0.003; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("usage cost total = %v, want 0.003", result.Usage.Cost.Total)
	}
	types := waitRequestLog(t, logPath, 7)
	if got := countStrings(types, "prompt"); got != 2 {
		t.Fatalf("request log = %v, want two prompts", types)
	}
	debugText := debugOut.String()
	if got := strings.Count(debugText, "phase=continuation attempt=1"); got != 1 {
		t.Fatalf("debug continuation lines = %d, want 1:\n%s", got, debugText)
	}
	for _, surface := range []string{result.Explanation, result.Warning, debugText} {
		if strings.Contains(surface, upstreamSecret) {
			t.Fatalf("upstream errorMessage leaked into %q", surface)
		}
	}
}

// emptySettledTurnSteps is the scripted sequence for one turn that settles
// with no assistant text and no error stop: an empty assistant message whose
// stopReason is the ordinary stop.
func emptySettledTurnSteps() []script.Step {
	return []script.Step{
		{Response: &script.Response{Success: true}},
		{Event: json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[]}}`)},
		{Event: json.RawMessage(`{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"stop"}}`)},
		{Event: json.RawMessage(`{"type":"agent_end","messages":[],"willRetry":false}`)},
		{Event: json.RawMessage(`{"type":"agent_settled"}`)},
	}
}

// TestWorkerContinuesAfterEmptySettledTurnThenCompletes covers the empty-stop
// happy continuation: the first turn settles with no assistant text and no
// error stop, the continuation turn completes, and the run reports the second
// turn's final text with exactly one continuation attempt and a warning
// naming it.
func TestWorkerContinuesAfterEmptySettledTurnThenCompletes(t *testing.T) {
	scriptConfig := happyPathScript("unused")
	// The first turn settles empty; the second turn carries the final text.
	secondTurn := []script.Step{
		{Response: &script.Response{Success: true}},
		{Event: json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[]}}`)},
		{Event: json.RawMessage(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"final answer text"}],"stopReason":"stop"}}`)},
		{Event: json.RawMessage(`{"type":"agent_end","messages":[],"willRetry":false}`)},
		{Event: json.RawMessage(`{"type":"agent_settled"}`)},
	}
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"prompt": {emptySettledTurnSteps(), secondTurn},
		"get_last_assistant_text": {
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{}`)}}},
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"text":"final answer text"}`)}}},
		},
	}
	logPath := setupFakePiEnv(t, scriptConfig)

	var debugOut bytes.Buffer
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
		Debug:     NewDebugSink(&debugOut),
	})

	if result.Status != StatusCompleted {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
	if result.Explanation != "final answer text" {
		t.Fatalf("explanation = %q, want the continuation turn's text", result.Explanation)
	}
	if result.ContinuationAttempts != 1 {
		t.Fatalf("continuationAttempts = %d, want 1", result.ContinuationAttempts)
	}
	if want := continuationSucceededWarning(1); result.Warning != want {
		t.Fatalf("warning = %q, want %q", result.Warning, want)
	}
	types := waitRequestLog(t, logPath, 7)
	if got := countStrings(types, "prompt"); got != 2 {
		t.Fatalf("request log = %v, want two prompts", types)
	}
	debugText := debugOut.String()
	if got := strings.Count(debugText, "phase=continuation attempt=1"); got != 1 {
		t.Fatalf("debug continuation lines = %d, want 1:\n%s", got, debugText)
	}
}

// TestWorkerContinuesAfterTextlessCutoffDespiteOlderPiReply ensures a
// textless newest message makes Pi's stale get_last_assistant_text response
// ineligible as the completed answer.
func TestWorkerContinuesAfterTextlessCutoffDespiteOlderPiReply(t *testing.T) {
	scriptConfig := happyPathScript("unused")
	firstTurn := []script.Step{
		{Response: &script.Response{Success: true}},
		{Event: json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[{"type":"text","text":"interim narration"}]}}`)},
		{Event: json.RawMessage(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"interim narration"}],"stopReason":"toolUse"}}`)},
		{Event: json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[{"type":"thinking","thinking":"..."}]}}`)},
		{Event: json.RawMessage(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"..."}],"stopReason":"length"}}`)},
		{Event: json.RawMessage(`{"type":"agent_end","messages":[],"willRetry":false}`)},
		{Event: json.RawMessage(`{"type":"agent_settled"}`)},
	}
	secondTurn := []script.Step{
		{Response: &script.Response{Success: true}},
		{Event: json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[]}}`)},
		{Event: json.RawMessage(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"final answer text"}],"stopReason":"stop"}}`)},
		{Event: json.RawMessage(`{"type":"agent_end","messages":[],"willRetry":false}`)},
		{Event: json.RawMessage(`{"type":"agent_settled"}`)},
	}
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"prompt": {firstTurn, secondTurn},
		"get_last_assistant_text": {
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"text":"interim narration"}`)}}},
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"text":"final answer text"}`)}}},
		},
	}
	logPath := setupFakePiEnv(t, scriptConfig)

	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusCompleted {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
	if result.Explanation != "final answer text" {
		t.Fatalf("explanation = %q, want the continuation turn's text", result.Explanation)
	}
	if result.ContinuationAttempts != 1 {
		t.Fatalf("continuationAttempts = %d, want 1", result.ContinuationAttempts)
	}
	types := waitRequestLog(t, logPath, 7)
	if got := countStrings(types, "prompt"); got != 2 {
		t.Fatalf("request log = %v, want two prompts", types)
	}
}

// TestWorkerStopsAfterOneContinuationWhenAnEmptySettledTurnRepeats covers the
// deterministic empty stop: the continuation turn settles with no newer
// assistant message, so the worker stops after exactly one continuation
// attempt with the empty-answer failure text.
func TestWorkerStopsAfterOneContinuationWhenAnEmptySettledTurnRepeats(t *testing.T) {
	scriptConfig := happyPathScript("unused")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"prompt": {
			emptySettledTurnSteps(),
			// The retried turn settles with no newer assistant message: no
			// message_start, no message_end.
			{
				{Response: &script.Response{Success: true}},
				{Event: json.RawMessage(`{"type":"agent_settled"}`)},
			},
		},
		"get_last_assistant_text": {
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{}`)}}},
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{}`)}}},
		},
	}
	logPath := setupFakePiEnv(t, scriptConfig)

	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if result.Error != "agent settled without producing final text" {
		t.Fatalf("error = %q, want the empty-answer wording", result.Error)
	}
	if result.ContinuationAttempts != 1 {
		t.Fatalf("continuationAttempts = %d, want exactly 1", result.ContinuationAttempts)
	}
	if want := "continuation attempt 1/2 after a turn that ended without a final answer; the run still ended without a final answer"; result.Warning != want {
		t.Fatalf("warning = %q, want %q", result.Warning, want)
	}
	types := waitRequestLog(t, logPath, 6)
	if got := countStrings(types, "prompt"); got != 2 {
		t.Fatalf("request log = %v, want exactly two prompts", types)
	}
}

// TestWorkerStopsAfterOneContinuationWhenNoNewAssistantMessageArrives covers
// the deterministic-rejection stop: the continuation turn settles with an
// error stop without producing a newer assistant message, so the worker stops
// after exactly one continuation attempt instead of spending the second.
func TestWorkerStopsAfterOneContinuationWhenNoNewAssistantMessageArrives(t *testing.T) {
	const upstreamSecret = "UPSTREAM-ERROR-SECRET-repeat-9c3d"
	scriptConfig := happyPathScript("unused")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"prompt": {
			errorStopTurnSteps(upstreamSecret),
			// The retried turn settles with the retained error classification
			// and no newer assistant message: no message_start, no message_end.
			{
				{Response: &script.Response{Success: true}},
				{Event: json.RawMessage(`{"type":"agent_settled"}`)},
			},
		},
		"get_last_assistant_text": {
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"text":"first turn text"}`)}}},
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"text":"first turn text"}`)}}},
		},
	}
	logPath := setupFakePiEnv(t, scriptConfig)

	var debugOut bytes.Buffer
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
		Debug:     NewDebugSink(&debugOut),
	})

	if result.Status != StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if want := "upstream/model turn ended with an error: " + upstreamSecret; result.Error != want {
		t.Fatalf("error = %q, want %q", result.Error, want)
	}
	if result.ContinuationAttempts != 1 {
		t.Fatalf("continuationAttempts = %d, want exactly 1", result.ContinuationAttempts)
	}
	// The warning carries the count and that the run still ended without a
	// final answer.
	if want := "continuation attempt 1/2 after a turn that ended without a final answer; the run still ended without a final answer"; result.Warning != want {
		t.Fatalf("warning = %q, want %q", result.Warning, want)
	}
	types := waitRequestLog(t, logPath, 6)
	if got := countStrings(types, "prompt"); got != 2 {
		t.Fatalf("request log = %v, want exactly two prompts", types)
	}
	debugText := debugOut.String()
	if got := strings.Count(debugText, "phase=continuation"); got != 1 {
		t.Fatalf("debug continuation lines = %d, want 1:\n%s", got, debugText)
	}
	for _, surface := range []string{result.Warning, debugText} {
		if strings.Contains(surface, upstreamSecret) {
			t.Fatalf("upstream errorMessage leaked into %q", surface)
		}
	}
}

// TestWorkerStopsAfterTwoContinuationAttempts covers the fixed bound: each
// retried turn produces a newer assistant message but still error-stops, so the
// worker spends exactly two continuation attempts and stops.
func TestWorkerStopsAfterTwoContinuationAttempts(t *testing.T) {
	const upstreamSecret = "UPSTREAM-ERROR-SECRET-bound-2b6c"
	scriptConfig := happyPathScript("unused")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"prompt": {
			errorStopTurnSteps(upstreamSecret),
			errorStopTurnSteps(upstreamSecret),
			errorStopTurnSteps(upstreamSecret),
		},
		"get_last_assistant_text": {
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"text":"first turn text"}`)}}},
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"text":"second turn text"}`)}}},
			{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"text":"third turn text"}`)}}},
		},
	}
	logPath := setupFakePiEnv(t, scriptConfig)

	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusFailed {
		t.Fatalf("status = %q, want failed", result.Status)
	}
	if want := "upstream/model turn ended with an error: " + upstreamSecret; result.Error != want {
		t.Fatalf("error = %q, want %q", result.Error, want)
	}
	if result.ContinuationAttempts != maxContinuationAttempts {
		t.Fatalf("continuationAttempts = %d, want %d", result.ContinuationAttempts, maxContinuationAttempts)
	}
	if want := "continuation attempt 2/2 after a turn that ended without a final answer; the run still ended without a final answer"; result.Warning != want {
		t.Fatalf("warning = %q, want %q", result.Warning, want)
	}
	types := waitRequestLog(t, logPath, 8)
	if got := countStrings(types, "prompt"); got != 3 {
		t.Fatalf("request log = %v, want exactly three prompts", types)
	}
}

// cancelOnMatchWriter cancels a context synchronously, from whichever
// goroutine writes the matching debug line, so the cancellation deterministically
// lands after that line and before the writer's caller continues. It is used to
// cancel exactly when the first turn's terminal text RPC completes.
type cancelOnMatchWriter struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	match  string
	cancel context.CancelFunc
}

func (w *cancelOnMatchWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	n, err := w.buf.Write(p)
	cancelled := w.cancel != nil && strings.Contains(w.buf.String(), w.match)
	w.mu.Unlock()
	if cancelled {
		w.cancel()
	}
	return n, err
}

// TestWorkerDoesNotContinueWhenContextCancelledAtErrorStop covers the first
// stop condition: a run whose context is already cancelled when the error stop
// is classified is never re-prompted.
func TestWorkerDoesNotContinueWhenContextCancelledAtErrorStop(t *testing.T) {
	const upstreamSecret = "UPSTREAM-ERROR-SECRET-cancel-4e8b"
	scriptConfig := happyPathScript("unused")
	scriptConfig.Triggers["prompt"] = errorStopTurnSteps(upstreamSecret)
	scriptConfig.Triggers["get_last_assistant_text"] = []script.Step{
		{Response: &script.Response{Success: true, Data: json.RawMessage(`{"text":"first turn text"}`)}},
	}
	logPath := setupFakePiEnv(t, scriptConfig)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Cancel as soon as the first turn's terminal text RPC completes: by then
	// the error stop is settled, so the worker's pre-retry context check is the
	// stop condition that fires.
	writer := &cancelOnMatchWriter{match: "rpc=get_last_assistant_text status=completed", cancel: cancel}
	result := New(fakePiBin).Run(ctx, WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
		Debug:     NewDebugSink(writer),
	})

	if result.Status != StatusCancelled {
		t.Fatalf("status = %q, want cancelled; error = %q", result.Status, result.Error)
	}
	if result.ContinuationAttempts != 0 {
		t.Fatalf("continuationAttempts = %d, want 0 for a cancelled run", result.ContinuationAttempts)
	}
	if result.Warning != "" {
		t.Fatalf("warning = %q, want none for a run that never retried", result.Warning)
	}
	types := waitRequestLog(t, logPath, 5)
	if got := countStrings(types, "prompt"); got != 1 {
		t.Fatalf("request log = %v, want exactly one prompt", types)
	}
}

func TestWorkerPartialExplanationUsesOneSharedUTF8ByteBudget(t *testing.T) {
	// These are many individually legal text_delta frames, not one oversized
	// frame. The older assistant message and the newer in-flight message share
	// one MaxFrameBytes budget: once the aggregate crosses it, eviction drops
	// the older retained text before the newer message's own prefix, and the
	// result seam must still return the newest ~budget bytes as bounded valid
	// UTF-8 rather than stopping or unbounded text.
	//
	// The volume is deliberately the smallest that exercises the seam. The
	// in-flight message alone must exceed the budget so the retained tail can
	// only come from it, and the older message needs just enough text to still
	// be resident when eviction begins, so the first drops cross the message
	// seam. Extra volume adds no coverage: the byte store and per-frame decode
	// cost scale with streamed bytes, and an oversized script is what made
	// this test blow past a tight deadline under -race on a loaded runner.
	chunk := strings.Repeat("界", 16384) // exactly 48 KiB of UTF-8
	firstDeltas := 2
	currentDeltas := MaxFrameBytes/len(chunk) + 1
	want := strings.Repeat("界", (MaxFrameBytes-2)/utf8.RuneLen('界'))
	promptSteps := []script.Step{
		{Response: &script.Response{Success: true}},
		{Event: json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[]}}`)},
	}
	for i := 0; i < firstDeltas; i++ {
		data, err := json.Marshal(map[string]any{
			"type":                  "message_update",
			"assistantMessageEvent": map[string]any{"type": "text_delta", "contentIndex": 0, "delta": chunk},
		})
		if err != nil {
			t.Fatalf("marshal first delta %d: %v", i, err)
		}
		promptSteps = append(promptSteps, script.Step{Event: data})
	}
	promptSteps = append(promptSteps, script.Step{Event: json.RawMessage(`{"type":"message_start","message":{"role":"toolResult"}}`)})
	for i := 0; i < currentDeltas; i++ {
		data, err := json.Marshal(map[string]any{
			"type":                  "message_update",
			"assistantMessageEvent": map[string]any{"type": "text_delta", "contentIndex": 0, "delta": chunk},
		})
		if err != nil {
			t.Fatalf("marshal current delta %d: %v", i, err)
		}
		promptSteps = append(promptSteps, script.Step{Event: data})
	}
	// Do not emit agent_settled: EOF returns through withThinking, making
	// this exercise the worker/result seam rather than final text. Exit only
	// after all deltas have flushed so the result is deterministic and quick.
	promptSteps = append(promptSteps, script.Step{Exit: true})
	scriptConfig := happyPathScript("unused")
	scriptConfig.Triggers["prompt"] = promptSteps
	setupFakePiEnv(t, scriptConfig)
	// The scripted stream is deterministic and finishes in a few seconds even
	// under -race, so this deadline is not a performance budget: it is a stall
	// guard that turns a genuine hang into a fast failure instead of waiting
	// out go test's default ten-minute package timeout, and it is far above
	// any measured or plausible -race runtime of the fixed workload.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	result := New(fakePiBin).Run(ctx, WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusError {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
	if result.Explanation != "" {
		t.Fatalf("explanation = %q, want absent on interrupted run", result.Explanation)
	}
	if len(result.PartialExplanation) != len(want) {
		t.Fatalf("partialExplanation = %d bytes, want exact bounded size %d", len(result.PartialExplanation), len(want))
	}
	if result.PartialExplanation != want {
		t.Fatal("partialExplanation did not preserve the most recent UTF-8 suffix")
	}
	if len(result.PartialExplanation) > MaxFrameBytes || !utf8.ValidString(result.PartialExplanation) {
		t.Fatalf("partialExplanation violates the %d-byte UTF-8 bound", MaxFrameBytes)
	}
}

// withTimeoutReserveFraction sets the worker's timeout reserve fraction for one
// test and restores it in t.Cleanup. A fraction of 2 leaves a reserve that is
// large compared to scheduler jitter under -race: the default 10 leaves only a
// fraction of the parent context, so stopping the interrupted turn and sending
// the wrap-up prompt can race the parent deadline on a slow, loaded runner.
func withTimeoutReserveFraction(t *testing.T, fraction int) {
	t.Helper()
	original := timeoutReserveFraction
	timeoutReserveFraction = fraction
	t.Cleanup(func() { timeoutReserveFraction = original })
}

// TestWorkerSpendsReserveOnWrapUpReport covers the working deadline: the first
// turn is accepted but never settles, the derived working context ends before
// the parent deadline, and the worker stops the turn, sends exactly one
// wrap-up prompt, and returns timed-out with the wrap-up reply as
// partialExplanation.
func TestWorkerSpendsReserveOnWrapUpReport(t *testing.T) {
	const wrapUpText = "Parsed 12 files and measured 40ms; the cache path is unfinished."
	scriptConfig := happyPathScript("unused")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"prompt": {
			// The first working turn is accepted but never settles, so the
			// derived working deadline is what ends the wait.
			{{Response: &script.Response{Success: true}}},
			// The single wrap-up turn is accepted, streams its report, and
			// settles.
			{
				{Response: &script.Response{Success: true}},
				{Event: json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[]}}`)},
				{Event: json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"` + wrapUpText + `"}}`)},
				{Event: json.RawMessage(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"` + wrapUpText + `"}],"stopReason":"stop"}}`)},
				{Event: json.RawMessage(`{"type":"agent_settled"}`)},
			},
		},
	}
	// Pi emits the turn's agent_settled before it answers the abort, so the
	// settlement wait after Abort may return immediately.
	scriptConfig.Triggers["abort"] = []script.Step{
		{Event: json.RawMessage(`{"type":"agent_settled"}`)},
		{Response: &script.Response{Success: true}},
	}
	logPath := setupFakePiEnv(t, scriptConfig)

	withTimeoutReserveFraction(t, 2)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	deadline, ok := ctx.Deadline()
	if !ok {
		t.Fatal("test context has no deadline")
	}
	result := New(fakePiBin).Run(ctx, WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusTimedOut {
		t.Fatalf("status = %q, want timed-out; result = %#v", result.Status, result)
	}
	if result.Error != "timed out: context deadline exceeded" {
		t.Fatalf("error = %q, want the exact timeout text", result.Error)
	}
	if result.PartialExplanation != wrapUpText {
		t.Fatalf("partialExplanation = %q, want %q", result.PartialExplanation, wrapUpText)
	}
	if result.Explanation != "" {
		t.Fatalf("explanation = %q, want empty on a timed-out run", result.Explanation)
	}
	if result.ContinuationAttempts != 0 {
		t.Fatalf("continuationAttempts = %d, want 0 for a wrap-up turn", result.ContinuationAttempts)
	}
	if !regexp.MustCompile(`^timeout wrap-up: stopping took \S+; report completed after \S+; earlier text: none; report thinking: medium$`).MatchString(result.Warning) {
		t.Fatalf("warning = %q, want the completed wrap-up line", result.Warning)
	}
	if finished := time.Now(); !finished.Before(deadline) {
		t.Fatalf("run finished at %v, not before the parent deadline %v", finished, deadline)
	}
	types := waitRequestLog(t, logPath, 6)
	if got := countStrings(types, "abort"); got != 1 {
		t.Fatalf("request log = %v, want exactly one abort", types)
	}
	if got := countStrings(types, "prompt"); got != 2 {
		t.Fatalf("request log = %v, want exactly two prompts", types)
	}
}

// TestWorkerPromptCrossingWorkDeadlineGetsWrapUp covers a prompt round trip
// that outlives the working deadline: the prompt goes out on the parent
// context, so when it returns the working context is already expired, the
// settlement gate is still armed, and the existing workDeadlineReached branch
// runs the wrap-up instead of ending the run with no report.
func TestWorkerPromptCrossingWorkDeadlineGetsWrapUp(t *testing.T) {
	const wrapUpText = "Parsed 12 files before the limit; the report streamed after the working deadline."
	scriptConfig := happyPathScript("unused")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"prompt": {
			// The first prompt round trip sleeps past the ~5.4s working
			// deadline and then succeeds without settling, so the following
			// waitSettled finds workCtx already expired.
			{
				{SleepMS: 5500},
				{Response: &script.Response{Success: true}},
			},
			// The single wrap-up turn is accepted, streams its report, and
			// settles.
			{
				{Response: &script.Response{Success: true}},
				{Event: json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[]}}`)},
				{Event: json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"` + wrapUpText + `"}}`)},
				{Event: json.RawMessage(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"` + wrapUpText + `"}],"stopReason":"stop"}}`)},
				{Event: json.RawMessage(`{"type":"agent_settled"}`)},
			},
		},
	}
	scriptConfig.Triggers["abort"] = []script.Step{
		{Event: json.RawMessage(`{"type":"agent_settled"}`)},
		{Response: &script.Response{Success: true}},
	}
	logPath := setupFakePiEnv(t, scriptConfig)

	warmFakePi(t)

	withTimeoutReserveFraction(t, 2)

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	result := New(fakePiBin).Run(ctx, WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusTimedOut {
		t.Fatalf("status = %q, want timed-out; result = %#v", result.Status, result)
	}
	if result.Error != "timed out: context deadline exceeded" {
		t.Fatalf("error = %q, want the exact timeout text", result.Error)
	}
	if result.PartialExplanation != wrapUpText {
		t.Fatalf("partialExplanation = %q, want the streamed report %q", result.PartialExplanation, wrapUpText)
	}
	if !regexp.MustCompile(`^timeout wrap-up: stopping took \S+; report completed after \S+; earlier text: none; report thinking: medium$`).MatchString(result.Warning) {
		t.Fatalf("warning = %q, want the completed wrap-up line", result.Warning)
	}
	types := waitRequestLog(t, logPath, 6)
	if got := countStrings(types, "abort"); got != 1 {
		t.Fatalf("request log = %v, want exactly one abort", types)
	}
	if got := countStrings(types, "prompt"); got != 2 {
		t.Fatalf("request log = %v, want exactly two prompts", types)
	}
}

// TestWorkerAnswerReadAcrossWorkDeadlineIsKept covers reading the answer after
// the turn settled: the read runs on the parent context, so a deadline that
// passes while the text is being fetched does not discard an answer the turn
// produced before the working deadline.
func TestWorkerAnswerReadAcrossWorkDeadlineIsKept(t *testing.T) {
	const answer = "The answer arrived after the working deadline."
	scriptConfig := happyPathScript("unused")
	scriptConfig.Triggers["prompt"] = []script.Step{
		{Response: &script.Response{Success: true}},
		{Event: json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[]}}`)},
		{Event: json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"` + answer + `"}}`)},
		{Event: json.RawMessage(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"` + answer + `"}],"stopReason":"stop"}}`)},
		{Event: json.RawMessage(`{"type":"agent_settled"}`)},
	}
	// The text read sleeps past the ~5.4s working deadline, then returns the
	// answer the settled turn already produced.
	scriptConfig.Triggers["get_last_assistant_text"] = []script.Step{
		{SleepMS: 5500},
		{Response: &script.Response{Success: true, Data: json.RawMessage(`{"text":"` + answer + `"}`)}},
	}
	setupFakePiEnv(t, scriptConfig)

	warmFakePi(t)

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	result := New(fakePiBin).Run(ctx, WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusCompleted {
		t.Fatalf("status = %q, want completed; result = %#v", result.Status, result)
	}
	if result.Explanation != answer {
		t.Fatalf("explanation = %q, want the settled answer %q", result.Explanation, answer)
	}
	if result.PartialExplanation != "" {
		t.Fatalf("partialExplanation = %q, want none on a completed run", result.PartialExplanation)
	}
}

// TestWorkerWrapUpSettlesWithoutReportText covers the wrap-up turn that settles
// carrying no report text: the worker still ends timed-out and its warning says
// no report text arrived.
func TestWorkerWrapUpSettlesWithoutReportText(t *testing.T) {
	scriptConfig := happyPathScript("unused")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"prompt": {
			// The first working turn is accepted but never settles, so the
			// derived working deadline is what ends the wait.
			{{Response: &script.Response{Success: true}}},
			// The wrap-up turn is accepted and settles without any text.
			{
				{Response: &script.Response{Success: true}},
				{Event: json.RawMessage(`{"type":"agent_settled"}`)},
			},
		},
	}
	scriptConfig.Triggers["abort"] = []script.Step{
		{Event: json.RawMessage(`{"type":"agent_settled"}`)},
		{Response: &script.Response{Success: true}},
	}
	setupFakePiEnv(t, scriptConfig)

	withTimeoutReserveFraction(t, 2)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	result := New(fakePiBin).Run(ctx, WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusTimedOut {
		t.Fatalf("status = %q, want timed-out; result = %#v", result.Status, result)
	}
	if result.PartialExplanation != "" {
		t.Fatalf("partialExplanation = %q, want none without report text", result.PartialExplanation)
	}
	if !regexp.MustCompile(`^timeout wrap-up: stopping took \S+; no report text after \S+; earlier text: none; report thinking: medium$`).MatchString(result.Warning) {
		t.Fatalf("warning = %q, want the no-report-text wrap-up line", result.Warning)
	}
}

// TestWorkerWrapUpLowersThinkingForReport covers the wrap-up turn run at the
// lowest thinking level the model offers: when that level is lower than the
// working level and Pi accepts the switch, the report uses it while the
// result still names the working level.
func TestWorkerWrapUpLowersThinkingForReport(t *testing.T) {
	scriptConfig := happyPathScript("unused")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"prompt": {
			// The first working turn is accepted but never settles, so the
			// derived working deadline is what ends the wait.
			{{Response: &script.Response{Success: true}}},
			// The wrap-up turn is accepted and settles without any text.
			{
				{Response: &script.Response{Success: true}},
				{Event: json.RawMessage(`{"type":"agent_settled"}`)},
			},
		},
	}
	scriptConfig.Triggers["abort"] = []script.Step{
		{Event: json.RawMessage(`{"type":"agent_settled"}`)},
		{Response: &script.Response{Success: true}},
	}
	// Deliberately unsorted: minimal is the lowest by reasoning order, not by
	// Pi's listing order.
	scriptConfig.Triggers["get_available_thinking_levels"] = []script.Step{
		{Response: &script.Response{Success: true, Data: json.RawMessage(`{"levels":["high","low","minimal","max"]}`)}},
	}
	scriptConfig.Triggers["set_thinking_level"] = []script.Step{
		{Response: &script.Response{Success: true}},
	}
	logPath := setupFakePiEnv(t, scriptConfig)

	withTimeoutReserveFraction(t, 2)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	result := New(fakePiBin).Run(ctx, WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusTimedOut {
		t.Fatalf("status = %q, want timed-out; result = %#v", result.Status, result)
	}
	if !regexp.MustCompile(`^timeout wrap-up: stopping took \S+; no report text after \S+; earlier text: none; report thinking: minimal$`).MatchString(result.Warning) {
		t.Fatalf("warning = %q, want the no-report-text wrap-up line at minimal", result.Warning)
	}
	if result.ThinkingLevel != "medium" {
		t.Fatalf("thinkingLevel = %q, want the working level medium unchanged", result.ThinkingLevel)
	}
	types := waitRequestLog(t, logPath, 8)
	if got := countStrings(types, "set_thinking_level"); got != 1 {
		t.Fatalf("request log = %v, want exactly one set_thinking_level", types)
	}
	abortIndex := slices.Index(types, "abort")
	setIndex := slices.Index(types, "set_thinking_level")
	if abortIndex < 0 || setIndex < abortIndex {
		t.Fatalf("request log = %v, want set_thinking_level after abort", types)
	}
	prompts := make([]int, 0, 2)
	for i, typ := range types {
		if typ == "prompt" {
			prompts = append(prompts, i)
		}
	}
	if len(prompts) != 2 || setIndex > prompts[1] {
		t.Fatalf("request log = %v, want set_thinking_level before the second prompt", types)
	}
}

// TestWorkerWrapUpKeepsThinkingWhenAlreadyLowest covers a working level that is
// already the lowest the model offers: the report runs at that level with no
// switch request.
func TestWorkerWrapUpKeepsThinkingWhenAlreadyLowest(t *testing.T) {
	scriptConfig := happyPathScript("unused")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"prompt": {
			// The first working turn is accepted but never settles, so the
			// derived working deadline is what ends the wait.
			{{Response: &script.Response{Success: true}}},
			// The wrap-up turn is accepted and settles without any text.
			{
				{Response: &script.Response{Success: true}},
				{Event: json.RawMessage(`{"type":"agent_settled"}`)},
			},
		},
	}
	scriptConfig.Triggers["abort"] = []script.Step{
		{Event: json.RawMessage(`{"type":"agent_settled"}`)},
		{Response: &script.Response{Success: true}},
	}
	scriptConfig.Triggers["get_available_thinking_levels"] = []script.Step{
		{Response: &script.Response{Success: true, Data: json.RawMessage(`{"levels":["medium","high"]}`)}},
	}
	logPath := setupFakePiEnv(t, scriptConfig)

	withTimeoutReserveFraction(t, 2)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	result := New(fakePiBin).Run(ctx, WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusTimedOut {
		t.Fatalf("status = %q, want timed-out; result = %#v", result.Status, result)
	}
	if !regexp.MustCompile(`^timeout wrap-up: stopping took \S+; no report text after \S+; earlier text: none; report thinking: medium$`).MatchString(result.Warning) {
		t.Fatalf("warning = %q, want the no-report-text wrap-up line at medium", result.Warning)
	}
	types := waitRequestLog(t, logPath, 7)
	if got := countStrings(types, "set_thinking_level"); got != 0 {
		t.Fatalf("request log = %v, want no set_thinking_level", types)
	}
}

// TestWorkerWrapUpKeepsThinkingWhenSwitchRejected covers Pi rejecting the
// switch to the lowest level: the report still runs at the working level.
func TestWorkerWrapUpKeepsThinkingWhenSwitchRejected(t *testing.T) {
	scriptConfig := happyPathScript("unused")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"prompt": {
			// The first working turn is accepted but never settles, so the
			// derived working deadline is what ends the wait.
			{{Response: &script.Response{Success: true}}},
			// The wrap-up turn is accepted and settles without any text.
			{
				{Response: &script.Response{Success: true}},
				{Event: json.RawMessage(`{"type":"agent_settled"}`)},
			},
		},
	}
	scriptConfig.Triggers["abort"] = []script.Step{
		{Event: json.RawMessage(`{"type":"agent_settled"}`)},
		{Response: &script.Response{Success: true}},
	}
	scriptConfig.Triggers["get_available_thinking_levels"] = []script.Step{
		{Response: &script.Response{Success: true, Data: json.RawMessage(`{"levels":["low","medium"]}`)}},
	}
	scriptConfig.Triggers["set_thinking_level"] = []script.Step{
		{Response: &script.Response{Success: false, Error: "rejected"}},
	}
	logPath := setupFakePiEnv(t, scriptConfig)

	withTimeoutReserveFraction(t, 2)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	result := New(fakePiBin).Run(ctx, WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusTimedOut {
		t.Fatalf("status = %q, want timed-out; result = %#v", result.Status, result)
	}
	if !regexp.MustCompile(`^timeout wrap-up: stopping took \S+; no report text after \S+; earlier text: none; report thinking: medium$`).MatchString(result.Warning) {
		t.Fatalf("warning = %q, want the no-report-text wrap-up line at medium", result.Warning)
	}
	types := waitRequestLog(t, logPath, 8)
	if got := countStrings(types, "set_thinking_level"); got != 1 {
		t.Fatalf("request log = %v, want exactly one set_thinking_level", types)
	}
}

// TestWorkerWrapUpReportCutOffAtTimeLimit covers the wrap-up turn that streams
// report text but never settles: the parent deadline ends it, the warning says
// the report was cut off, and partialExplanation is the streamed text.
func TestWorkerWrapUpReportCutOffAtTimeLimit(t *testing.T) {
	const wrapUpText = "Parsed 12 files before the limit; the report is unfinished."
	scriptConfig := happyPathScript("unused")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"prompt": {
			// The first working turn is accepted but never settles, so the
			// derived working deadline is what ends the wait.
			{{Response: &script.Response{Success: true}}},
			// The wrap-up turn is accepted and streams its report but never
			// settles, so the parent deadline ends the report wait.
			{
				{Response: &script.Response{Success: true}},
				{Event: json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[]}}`)},
				{Event: json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"` + wrapUpText + `"}}`)},
			},
		},
	}
	scriptConfig.Triggers["abort"] = []script.Step{
		{Event: json.RawMessage(`{"type":"agent_settled"}`)},
		{Response: &script.Response{Success: true}},
	}
	setupFakePiEnv(t, scriptConfig)

	withTimeoutReserveFraction(t, 2)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	result := New(fakePiBin).Run(ctx, WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusTimedOut {
		t.Fatalf("status = %q, want timed-out; result = %#v", result.Status, result)
	}
	if result.PartialExplanation != wrapUpText {
		t.Fatalf("partialExplanation = %q, want the streamed report %q", result.PartialExplanation, wrapUpText)
	}
	if !regexp.MustCompile(`^timeout wrap-up: stopping took \S+; report cut off at the time limit after \S+; earlier text: none; report thinking: medium$`).MatchString(result.Warning) {
		t.Fatalf("warning = %q, want the cut-off wrap-up line", result.Warning)
	}
}

// TestWorkerWrapUpReportCutOffKeepsEarlierTextFlag covers the cut-off wrap-up
// when the interrupted working turn had already streamed assistant text: the
// warning still reports the cut-off report and adds that earlier text was
// present.
func TestWorkerWrapUpReportCutOffKeepsEarlierTextFlag(t *testing.T) {
	const wrapUpText = "Parsed 12 files before the limit; the report is unfinished."
	scriptConfig := happyPathScript("unused")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"prompt": {
			// The first working turn streams assistant text but never settles,
			// so the derived working deadline is what ends the wait.
			{
				{Response: &script.Response{Success: true}},
				{Event: json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[]}}`)},
				{Event: json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Read the config and started step 2."}}`)},
			},
			// The wrap-up turn is accepted and streams its report but never
			// settles, so the parent deadline ends the report wait.
			{
				{Response: &script.Response{Success: true}},
				{Event: json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[]}}`)},
				{Event: json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"` + wrapUpText + `"}}`)},
			},
		},
	}
	scriptConfig.Triggers["abort"] = []script.Step{
		{Event: json.RawMessage(`{"type":"agent_settled"}`)},
		{Response: &script.Response{Success: true}},
	}
	setupFakePiEnv(t, scriptConfig)

	withTimeoutReserveFraction(t, 2)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	result := New(fakePiBin).Run(ctx, WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusTimedOut {
		t.Fatalf("status = %q, want timed-out; result = %#v", result.Status, result)
	}
	if result.PartialExplanation != wrapUpText {
		t.Fatalf("partialExplanation = %q, want the streamed report %q", result.PartialExplanation, wrapUpText)
	}
	if !regexp.MustCompile(`^timeout wrap-up: stopping took \S+; report cut off at the time limit after \S+; earlier text: present; report thinking: medium$`).MatchString(result.Warning) {
		t.Fatalf("warning = %q, want the cut-off wrap-up line with earlier text present", result.Warning)
	}
}

// TestWorkerWrapUpPromptRejected covers Pi rejecting the wrap-up prompt: no
// report turn starts and the warning says the prompt could not be sent.
func TestWorkerWrapUpPromptRejected(t *testing.T) {
	scriptConfig := happyPathScript("unused")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"prompt": {
			// The first working turn is accepted but never settles, so the
			// derived working deadline is what ends the wait.
			{{Response: &script.Response{Success: true}}},
			// The wrap-up prompt is rejected, so no report turn ever starts.
			{{Response: &script.Response{Success: false, Error: "prompt rejected"}}},
		},
	}
	scriptConfig.Triggers["abort"] = []script.Step{
		{Event: json.RawMessage(`{"type":"agent_settled"}`)},
		{Response: &script.Response{Success: true}},
	}
	withTimeoutReserveFraction(t, 2)

	setupFakePiEnv(t, scriptConfig)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	start := time.Now()
	result := New(fakePiBin).Run(ctx, WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})
	elapsed := time.Since(start)

	if ctx.Err() != nil {
		t.Fatalf("ctx.Err() = %v, want nil: the worker must return before the parent deadline", ctx.Err())
	}
	if elapsed >= 3*time.Second {
		t.Fatalf("elapsed = %v, want < 3s: the rejected wrap-up must not wait out the 2s reserve", elapsed)
	}
	if result.Status != StatusTimedOut {
		t.Fatalf("status = %q, want timed-out; result = %#v", result.Status, result)
	}
	if !regexp.MustCompile(`^timeout wrap-up: stopping took \S+; report prompt could not be sent; earlier text: none; report thinking: medium$`).MatchString(result.Warning) {
		t.Fatalf("warning = %q, want the prompt-could-not-be-sent wrap-up line", result.Warning)
	}
}

// TestWorkerParentCancellationSkipsWrapUp covers the parent cancellation: the
// first turn is accepted but never settles, the parent context is cancelled
// mid-turn, and the worker returns cancelled with no abort and no wrap-up
// prompt.
func TestWorkerParentCancellationSkipsWrapUp(t *testing.T) {
	scriptConfig := happyPathScript("unused")
	scriptConfig.TriggerSequences = map[string][][]script.Step{
		"prompt": {
			{{Response: &script.Response{Success: true}}},
		},
	}
	logPath := setupFakePiEnv(t, scriptConfig)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Cancel once the first prompt is in flight, so the cancellation, not the
	// parent deadline, ends the wait.
	go func() {
		timer := time.NewTicker(5 * time.Millisecond)
		defer timer.Stop()
		deadline := time.After(2 * time.Second)
		for {
			select {
			case <-timer.C:
				if countStrings(readRequestLog(logPath), "prompt") >= 1 {
					cancel()
					return
				}
			case <-deadline:
				return
			}
		}
	}()
	result := New(fakePiBin).Run(ctx, WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusCancelled {
		t.Fatalf("status = %q, want cancelled; error = %q", result.Status, result.Error)
	}
	if result.PartialExplanation != "" {
		t.Fatalf("partialExplanation = %q, want none for a cancelled run", result.PartialExplanation)
	}
	if strings.Contains(result.Warning, "timeout wrap-up") {
		t.Fatalf("warning = %q, want no wrap-up warning for a cancelled run", result.Warning)
	}
	types := waitRequestLog(t, logPath, 4)
	if got := countStrings(types, "prompt"); got != 1 {
		t.Fatalf("request log = %v, want exactly one prompt", types)
	}
	if got := countStrings(types, "abort"); got != 0 {
		t.Fatalf("request log = %v, want no abort on cancellation", types)
	}
}

func TestWorkerTimeoutCleansUpProcessAndSession(t *testing.T) {
	script := &script.Script{Triggers: map[string][]script.Step{
		"get_available_models": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[{"provider":"acme","id":"m-1"}]}`)}},
		},
		"set_model": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"provider":"acme","id":"m-1"}`)}},
		},
		"prompt": {
			{Response: &script.Response{Success: true}},
			{SleepMS: 10000},
		},
	}}
	setupFakePiEnv(t, script)
	metaPath := filepath.Join(t.TempDir(), "meta.json")
	t.Setenv("FAKEPI_META", metaPath)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	result := New(fakePiBin).Run(ctx, WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusTimedOut {
		t.Fatalf("status = %q, want timed-out; error = %q", result.Status, result.Error)
	}
	if result.Error == "" {
		t.Fatalf("timed-out result must carry an error message")
	}
	if _, err := os.Stat(sessionDirFromMeta(t, metaPath)); !os.IsNotExist(err) {
		t.Fatalf("session directory left behind after timeout: %v", err)
	}
}

func TestWorkerCancellationCleansUp(t *testing.T) {
	script := &script.Script{Triggers: map[string][]script.Step{
		"get_available_models": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[{"provider":"acme","id":"m-1"}]}`)}},
		},
		"set_model": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"provider":"acme","id":"m-1"}`)}},
		},
		"prompt": {
			{Response: &script.Response{Success: true}},
			{SleepMS: 10000},
		},
	}}
	setupFakePiEnv(t, script)
	metaPath := filepath.Join(t.TempDir(), "meta.json")
	t.Setenv("FAKEPI_META", metaPath)
	ctx, cancel := context.WithCancel(context.Background())
	timer := time.AfterFunc(150*time.Millisecond, cancel)
	defer timer.Stop()
	result := New(fakePiBin).Run(ctx, WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusCancelled {
		t.Fatalf("status = %q, want cancelled; error = %q", result.Status, result.Error)
	}
	if _, err := os.Stat(sessionDirFromMeta(t, metaPath)); !os.IsNotExist(err) {
		t.Fatalf("session directory left behind after cancellation: %v", err)
	}
}

func TestWorkerAlreadyExpiredDeadlineIsTimedOutWithoutLaunchingPi(t *testing.T) {
	// An already-expired deadline must yield StatusTimedOut (exit 7 path)
	// and must not launch the host executable at all. Regression: the
	// pre-launch ctx.Err() check used to map DeadlineExceeded to cancelled.
	metaPath := filepath.Join(t.TempDir(), "meta.json")
	t.Setenv("FAKEPI_META", metaPath)
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	result := New(fakePiBin).Run(ctx, WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusTimedOut {
		t.Fatalf("status = %q, want timed-out; error = %q", result.Status, result.Error)
	}
	if result.Error == "" {
		t.Fatalf("timed-out result must carry an error message")
	}
	if _, err := os.Stat(metaPath); !os.IsNotExist(err) {
		t.Fatalf("pi was launched for an already-expired run")
	}
}

// deadlineBeforeStartContext is a context whose first Err() call (the
// worker's pre-launch check) reports nil while its Done channel is already
// closed. The child launch then fails deterministically with
// DeadlineExceeded before spawning anything, exercising the start-failure
// classification without sleeping.
type deadlineBeforeStartContext struct {
	context.Context
	mu    sync.Mutex
	calls int
}

func (c *deadlineBeforeStartContext) Done() <-chan struct{} {
	closed := make(chan struct{})
	close(closed)
	return closed
}

func (c *deadlineBeforeStartContext) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if c.calls >= 2 {
		return context.DeadlineExceeded
	}
	return nil
}

func TestWorkerStartFailureFromDeadlineExceededIsTimedOut(t *testing.T) {
	// A start failure caused by DeadlineExceeded must yield StatusTimedOut
	// (exit 7 path), not cancelled or unavailable. Regression: the
	// proc.Start error path used to map DeadlineExceeded to cancelled.
	metaPath := filepath.Join(t.TempDir(), "meta.json")
	t.Setenv("FAKEPI_META", metaPath)
	ctx := &deadlineBeforeStartContext{Context: context.Background()}
	result := New(fakePiBin).Run(ctx, WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusTimedOut {
		t.Fatalf("status = %q, want timed-out; error = %q", result.Status, result.Error)
	}
	if !strings.Contains(result.Error, "timed out") {
		t.Fatalf("error = %q, want timed-out detail", result.Error)
	}
	if _, err := os.Stat(metaPath); !os.IsNotExist(err) {
		t.Fatalf("pi was launched for a start that failed with DeadlineExceeded")
	}
}

func TestWorkerAlreadyCancelledContextIsCancelledWithoutLaunchingPi(t *testing.T) {
	// An already-cancelled context must yield StatusCancelled (exit 8
	// path) and must not launch the host executable at all. Explicit
	// cancellation stays cancelled even after the regression fix.
	metaPath := filepath.Join(t.TempDir(), "meta.json")
	t.Setenv("FAKEPI_META", metaPath)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := New(fakePiBin).Run(ctx, WorkerRequest{
		Model:     "acme/m-1",
		Prompt:    "go",
		Workspace: t.TempDir(),
	})

	if result.Status != StatusCancelled {
		t.Fatalf("status = %q, want cancelled; error = %q", result.Status, result.Error)
	}
	if _, err := os.Stat(metaPath); !os.IsNotExist(err) {
		t.Fatalf("pi was launched for an already-cancelled run")
	}
}

func TestWorkerRejectsInvalidInputWithoutLaunchingPi(t *testing.T) {
	worker := New(fakePiBin)
	workspace := t.TempDir()
	tests := []struct {
		name string
		req  WorkerRequest
	}{
		{"empty prompt", WorkerRequest{Model: "acme/m-1", Workspace: workspace}},
		{"empty model", WorkerRequest{Prompt: "go", Workspace: workspace}},
		{"empty workspace", WorkerRequest{Model: "acme/m-1", Prompt: "go"}},
		{"malformed model", WorkerRequest{Model: "acme", Prompt: "go", Workspace: workspace}},
		{"model without id", WorkerRequest{Model: "acme/", Prompt: "go", Workspace: workspace}},
		{"model without provider", WorkerRequest{Model: "/m-1", Prompt: "go", Workspace: workspace}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := worker.Run(context.Background(), test.req)
			if result.Status != StatusFailed {
				t.Fatalf("status = %q, want failed; error = %q", result.Status, result.Error)
			}
			if result.Error == "" {
				t.Fatalf("error must not be empty")
			}
		})
	}
}

// newTranscriptDir creates <tmp>/<runId>/worker-1, the directory a worker
// host hands the worker, and returns it.
func newTranscriptDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "20261001T101500Z-4242", "worker-1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("create transcript directory: %v", err)
	}
	return dir
}

// TestWorkerReportsTheTranscriptItKept requires that a worker with a
// transcript directory runs Pi with that session directory, leaves the
// session file there, and reports it; and that without one it reports
// nothing, even though Pi named a session file in its temporary directory.
func TestWorkerReportsTheTranscriptItKept(t *testing.T) {
	setupFakePiEnv(t, happyPathScript("done"))
	dir := newTranscriptDir(t)
	result := New(fakePiBin).Run(context.Background(), WorkerRequest{
		Model:         "acme/m-1",
		Prompt:        "go",
		Workspace:     t.TempDir(),
		TranscriptDir: dir,
	})
	want := filepath.Join(dir, "fakepi-session.jsonl")
	if result.Status != StatusCompleted || result.Transcript != want {
		t.Fatalf("result = (%q, transcript %q), want completed with transcript %q; error = %q", result.Status, result.Transcript, want, result.Error)
	}
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("transcript after the worker closed: %v", err)
	}

	result = New(fakePiBin).Run(context.Background(), WorkerRequest{Model: "acme/m-1", Prompt: "go", Workspace: t.TempDir()})
	if result.Status != StatusCompleted || result.Transcript != "" {
		t.Fatalf("result = (%q, transcript %q), want completed with no transcript", result.Status, result.Transcript)
	}
}

// TestWorkerReportsNoTranscriptOutsideItsDirectory requires that a session
// file Pi names anywhere but directly in the transcript directory is never
// echoed, and neither is one Pi never wrote.
func TestWorkerReportsNoTranscriptOutsideItsDirectory(t *testing.T) {
	dir := newTranscriptDir(t)
	elsewhere := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(elsewhere, []byte("{}\n"), 0o600); err != nil {
		t.Fatalf("write session file elsewhere: %v", err)
	}
	for name, sessionFile := range map[string]string{
		"elsewhere":   elsewhere,
		"nested":      filepath.Join(dir, "sub", "session.jsonl"),
		"unclean":     dir + "/../worker-1/fakepi-session.jsonl",
		"not written": filepath.Join(dir, "never.jsonl"),
	} {
		t.Run(name, func(t *testing.T) {
			s := happyPathScript("done")
			data, _ := json.Marshal(sessionFile)
			s.Triggers["get_state"] = []script.Step{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"medium","sessionFile":` + string(data) + `}`)}}}
			setupFakePiEnv(t, s)
			result := New(fakePiBin).Run(context.Background(), WorkerRequest{Model: "acme/m-1", Prompt: "go", Workspace: t.TempDir(), TranscriptDir: dir})
			if result.Status != StatusCompleted || result.Transcript != "" {
				t.Fatalf("result = (%q, transcript %q), want completed with no transcript", result.Status, result.Transcript)
			}
		})
	}
}

// TestWorkerCancellationKeepsThePartialTranscript requires that a worker
// cancelled mid-turn leaves its transcript directory and the session file
// written so far, and still reports it.
func TestWorkerCancellationKeepsThePartialTranscript(t *testing.T) {
	setupFakePiEnv(t, &script.Script{Triggers: map[string][]script.Step{
		"get_available_models": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"models":[{"provider":"acme","id":"m-1"}]}`)}},
		},
		"set_model": {
			{Response: &script.Response{Success: true, Data: json.RawMessage(`{"provider":"acme","id":"m-1"}`)}},
		},
		"prompt": {
			{Response: &script.Response{Success: true}},
			{SleepMS: 10000},
		},
	}})
	dir := newTranscriptDir(t)
	ctx, cancel := context.WithCancel(context.Background())
	timer := time.AfterFunc(150*time.Millisecond, cancel)
	defer timer.Stop()
	result := New(fakePiBin).Run(ctx, WorkerRequest{Model: "acme/m-1", Prompt: "go", Workspace: t.TempDir(), TranscriptDir: dir})

	want := filepath.Join(dir, "fakepi-session.jsonl")
	if result.Status != StatusCancelled || result.Transcript != want {
		t.Fatalf("result = (%q, transcript %q), want cancelled with transcript %q", result.Status, result.Transcript, want)
	}
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("partial transcript after cancellation: %v", err)
	}
}
