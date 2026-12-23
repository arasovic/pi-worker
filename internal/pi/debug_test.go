package pi

import (
	"bytes"
	"context"
	"os"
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

var lineBodyRe = regexp.MustCompile(`^\[pi-worker \+(?:[0-9.]+(?:ns|µs|ms|s|m|h))+\] (.*)$`)

// debugBodies returns each debug line without its elapsed-time prefix.
func debugBodies(t *testing.T, out string) []string {
	t.Helper()
	var bodies []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		match := lineBodyRe.FindStringSubmatch(line)
		if match == nil {
			t.Fatalf("not a debug line: %q", line)
		}
		bodies = append(bodies, match[1])
	}
	return bodies
}

func TestDebugSinkWritesSafeBoundedLines(t *testing.T) {
	var out bytes.Buffer
	scope := newDebugSink(&out, time.Now().Add(-2*time.Minute)).Worker(1)
	scope.Log("phase=starting", "provider=acme", "model=m-1")
	scope.Log("phase=model-output", "elapsed=hostile\r\n[pi-worker +99s] forged", "model=ls\tname", "note=bell\x07")
	// Three-byte runes, so that the cut falls inside one.
	scope.Log("phase=model-output", "elapsed="+strings.Repeat("界", 200))

	bodies := debugBodies(t, out.String())
	want := []string{
		"worker=1 phase=starting provider=acme model=m-1",
		"worker=1 phase=model-output elapsed=hostile??[pi-worker +99s] forged model=ls?name note=bell?",
	}
	if len(bodies) != 3 || !slices.Equal(bodies[:2], want) {
		t.Fatalf("lines = %q, want %q and a cut third line", bodies, want)
	}
	last := strings.Split(out.String(), "\n")[2]
	if len(last) > debugMaxLineBytes || len(last) < debugMaxLineBytes-utf8.UTFMax || !utf8.ValidString(last) {
		t.Errorf("cut line is %d bytes, valid=%v, want just under %d", len(last), utf8.ValidString(last), debugMaxLineBytes)
	}
}

func TestDisabledDebugDoesNothing(t *testing.T) {
	var nilSink *DebugSink
	silent := NewDebugSink(nil)
	silent.newHeartbeatTimer = func(time.Duration) debugTimer {
		t.Error("a disabled sink made a heartbeat timer")
		return nil
	}
	for _, scope := range []*WorkerScope{nil, nilSink.Worker(1), silent.Worker(1)} {
		scope.Log(debugStarting, "provider=acme")
		scope.LogTerminal(debugSettled)
		scope.startHeartbeat(func() bool { return true })()
	}
}

func TestDebugBudgetKeepsRoomForHeartbeatAndTerminalLines(t *testing.T) {
	var out bytes.Buffer
	sink := NewDebugSink(&out)
	scope := sink.Worker(1)
	for range debugRegularLineBudget + 1 {
		scope.Log(debugModelOutput, "elapsed=0s")
	}
	for range debugHeartbeatLineBudget + 1 {
		sink.logHeartbeat(scope, debugWaiting)
	}
	for range debugTerminalLineBudget + 1 {
		scope.LogTerminal(debugSettled)
	}

	bodies := debugBodies(t, out.String())
	if len(bodies) != debugLineBudget {
		t.Fatalf("lines = %d, want the hard bound %d", len(bodies), debugLineBudget)
	}
	for _, body := range bodies[len(bodies)-debugTerminalLineBudget:] {
		if body != "worker=1 "+debugSettled {
			t.Errorf("terminal line displaced by %q", body)
		}
	}
	if got := strings.Count(out.String(), debugBudgetExhausted); got != 1 {
		t.Errorf("budget notices = %d, want 1", got)
	}
}

func TestDebugWorkersShareOneSinkAndBudget(t *testing.T) {
	var out bytes.Buffer
	sink := NewDebugSink(&out)
	var wg sync.WaitGroup
	for id := 1; id <= 3; id++ {
		scope := sink.Worker(id)
		// One line each before the flood, so that all three appear.
		scope.Log(debugModelOutput, "elapsed=0s")
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range debugRegularLineBudget {
				scope.Log(debugModelOutput, "elapsed=0s")
			}
		}()
	}
	wg.Wait()

	bodies := debugBodies(t, out.String())
	if len(bodies) != debugRegularLineBudget+1 {
		t.Fatalf("lines = %d, want one shared budget of %d and the notice", len(bodies), debugRegularLineBudget)
	}
	seen := map[string]bool{}
	for _, body := range bodies {
		if strings.Count(body, "worker=") != 1 {
			t.Errorf("interleaved line %q", body)
		}
		seen[strings.Fields(body)[0]] = true
	}
	if len(seen) != 3 {
		t.Errorf("workers seen = %v, want three", seen)
	}
	if last := bodies[len(bodies)-1]; !strings.HasSuffix(last, " "+debugBudgetExhausted) {
		t.Errorf("last line = %q, want the notice", last)
	}
}

func TestWorkerDebugFloodKeepsTheFinalStatus(t *testing.T) {
	pair := []script.Step{
		emit(`{"type":"tool_execution_start","toolName":"read"}`),
		emit(`{"type":"tool_execution_end","toolName":"read"}`),
	}
	// The flood follows the settlement, so it is read with the final text.
	prompt := settledTurn(pair...)
	for range debugRegularLineBudget {
		prompt = append(prompt, pair...)
	}
	scripted := modelScript(prompt...)
	scripted.Triggers["get_last_assistant_text"] = []script.Step{textReply("done")}
	var out bytes.Buffer

	result, _ := runScripted(t, context.Background(), New(fakePiBin), scripted, WorkerRequest{Debug: NewDebugSink(&out)})

	if result.Status != StatusCompleted {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
	bodies := debugBodies(t, out.String())
	// The regular lines, one notice, the settlement and the final status.
	if len(bodies) != debugRegularLineBudget+3 {
		t.Fatalf("lines = %d, want %d", len(bodies), debugRegularLineBudget+3)
	}
	settled := slices.Index(bodies, "worker=1 phase=settled")
	notice := slices.Index(bodies, "worker=1 "+debugBudgetExhausted)
	if settled < 0 || notice < settled {
		t.Errorf("settled at line %d, notice at line %d", settled, notice)
	}
	if last := bodies[len(bodies)-1]; !strings.HasPrefix(last, "worker=1 status=completed total=") {
		t.Errorf("last line = %q, want the final status", last)
	}
}

func TestWorkerDebugCarriesNoContent(t *testing.T) {
	const secret = "SECRET-7f3a"
	t.Setenv("PI_WORKER_TEST_SECRET", secret+"-env")
	t.Setenv("FAKEPI_STDERR", secret+"-stderr")
	workspace := filepath.Join(t.TempDir(), secret+"-workspace")
	if err := os.Mkdir(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	long := secret + strings.Repeat("x", 10_000)
	content := `{"content":[{"type":"text","text":"` + secret + `-result"}]}`
	scripted := modelScript(settledTurn(
		emit(`{"type":"agent_start"}`),
		emit(`{"type":"message_start"}`),
		textDelta(secret+"-delta"),
		emit(`{"type":"tool_execution_start","toolCallId":"c1","toolName":"read","args":{"pattern":"`+secret+`-args"}}`),
		emit(`{"type":"tool_execution_update","toolCallId":"c1","toolName":"read","partialResult":`+content+`}`),
		emit(`{"type":"tool_execution_end","toolCallId":"c1","toolName":"read","result":`+content+`}`),
		emit(`{"type":"`+long+`","payload":"`+secret+`-payload"}`),
		emit(`{"type":"tool_execution_start","toolCallId":"c2","toolName":"`+long+`"}`),
		emit(`{"type":"tool_execution_end","toolCallId":"c2","toolName":"`+long+`"}`),
		assistantEnd(secret+"-message", "", ""),
	)...)
	scripted.Triggers["get_last_assistant_text"] = []script.Step{textReply(secret + "-answer")}
	var out bytes.Buffer

	result, _ := runScripted(t, context.Background(), New(fakePiBin), scripted, WorkerRequest{
		Prompt:    "solve " + secret,
		Workspace: workspace,
		WorkerID:  2,
		Debug:     NewDebugSink(&out),
	})

	if result.Status != StatusCompleted {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
	if strings.Contains(out.String(), secret) {
		t.Errorf("debug output leaked content:\n%s", out.String())
	}
	want := []string{"phase=starting provider=acme model=m-1 thinking-requested=default"}
	for _, rpc := range []string{"get_available_models", "set_model", "get_state"} {
		want = append(want, "rpc="+rpc+" status=started", "rpc="+rpc+" status=completed duration=")
	}
	want = append(want,
		"phase=thinking-confirmed thinking-effective=medium",
		"rpc=prompt status=started", "rpc=prompt status=completed duration=",
		"phase=model-output elapsed=",
		"tool=read status=started", "tool=read status=completed duration=",
		"tool=unknown status=started", "tool=unknown status=completed duration=",
		"phase=settled",
		"rpc=get_last_assistant_text status=started", "rpc=get_last_assistant_text status=completed duration=",
		"status=completed total=",
	)
	measured := regexp.MustCompile(`(duration|elapsed|total)=\S+`)
	got := debugBodies(t, out.String())
	for i := range got {
		got[i] = strings.TrimPrefix(measured.ReplaceAllString(got[i], "$1="), "worker=2 ")
	}
	if !slices.Equal(got, want) {
		t.Errorf("lines = %q, want %q", got, want)
	}
}
