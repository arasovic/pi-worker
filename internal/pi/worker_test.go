package pi

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
)

func TestWorkerCompletesWithTheFinalText(t *testing.T) {
	tests := []struct {
		name, provider, id string
	}{
		{name: "plain id", provider: "acme", id: "m-1"},
		{name: "slash, colon and space in the id", provider: "acme", id: "org/m 1:free"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			model := `{"provider":"` + tt.provider + `","id":"` + tt.id + `"}`
			scripted := answerScript("The answer is 42.")
			scripted.Triggers["get_available_models"] = []script.Step{reply(`{"models":[{"provider":"acme","id":"other"},` + model + `]}`)}
			scripted.Triggers["set_model"] = []script.Step{reply(model)}
			scripted.Triggers["get_state"] = []script.Step{reply(`{"model":` + model + `,"thinkingLevel":"medium"}`)}
			pidFile := filepath.Join(t.TempDir(), "fakepi.pid")
			t.Setenv("FAKEPI_PIDFILE", pidFile)

			selector := tt.provider + "/" + tt.id
			var started []int
			result, requests := runScripted(t, context.Background(), New(fakePiBin), scripted, WorkerRequest{
				Model:          selector,
				OnProcessStart: func(workerID, pid int) { started = append(started, workerID, pid) },
			})

			want := WorkerResult{Status: StatusCompleted, Model: selector, ThinkingLevel: ThinkingMedium, Explanation: "The answer is 42."}
			if !reflect.DeepEqual(result, want) {
				t.Errorf("result = %#v, want %#v", result, want)
			}
			if requests != runRequests {
				t.Errorf("requests = %q, want %q", requests, runRequests)
			}
			pid, err := os.ReadFile(pidFile)
			if err != nil {
				t.Fatalf("read pid file: %v", err)
			}
			// The observer gets the raw worker id, here 0, never the debug label.
			if len(started) != 2 || started[0] != 0 || strconv.Itoa(started[1]) != string(pid) {
				t.Errorf("process starts = %v, want [0 %s]", started, pid)
			}
		})
	}
}

func TestWorkerRefusesBadRequestsWithoutLaunchingPi(t *testing.T) {
	workspace := t.TempDir()
	meta := filepath.Join(t.TempDir(), "meta.json")
	t.Setenv("FAKEPI_META", meta)
	valid := WorkerRequest{Model: "acme/m-1", Prompt: "go", Workspace: workspace}
	tests := []struct {
		name   string
		change func(*WorkerRequest)
		want   string
	}{
		{"empty prompt", func(r *WorkerRequest) { r.Prompt = "" }, "prompt is required"},
		{"empty model", func(r *WorkerRequest) { r.Model = "" }, "model is required"},
		{"empty workspace", func(r *WorkerRequest) { r.Workspace = "" }, "workspace is required"},
		{"model without slash", func(r *WorkerRequest) { r.Model = "acme" }, `invalid model selector "acme": expected provider/model`},
		{"model without id", func(r *WorkerRequest) { r.Model = "acme/" }, `invalid model selector "acme/": expected provider/model`},
		{"model without provider", func(r *WorkerRequest) { r.Model = "/m-1" }, `invalid model selector "/m-1": expected provider/model`},
		{"unknown thinking level", func(r *WorkerRequest) { r.ThinkingLevel = "ultra" }, `invalid thinking level "ultra"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := valid
			tt.change(&req)
			result := New(fakePiBin).Run(context.Background(), req)
			if result.Status != StatusFailed || result.Error != tt.want {
				t.Errorf("result = (%q, %q), want failed %q", result.Status, result.Error, tt.want)
			}
		})
	}
	if _, err := os.Stat(meta); !os.IsNotExist(err) {
		t.Errorf("pi was launched for a refused request: %v", err)
	}
}

// deadlineBeforeStartContext passes the worker's first Err check while Done is
// already closed, so the process start itself fails with DeadlineExceeded.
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

func TestWorkerEndedContextLaunchesNothing(t *testing.T) {
	tests := []struct {
		name   string
		ctx    context.Context
		status Status
		want   string
	}{
		{"cancelled", cancelledContext(), StatusCancelled, "cancelled: context canceled"},
		{"deadline passed", expiredContext(), StatusTimedOut, "timed out: context deadline exceeded"},
		{"deadline passes before the start", &deadlineBeforeStartContext{Context: context.Background()}, StatusTimedOut, "timed out: context deadline exceeded"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			meta := filepath.Join(t.TempDir(), "meta.json")
			t.Setenv("FAKEPI_META", meta)
			result := New(fakePiBin).Run(tt.ctx, WorkerRequest{Model: "acme/m-1", Prompt: "go", Workspace: t.TempDir()})
			if result.Status != tt.status || result.Error != tt.want {
				t.Errorf("result = (%q, %q), want (%q, %q)", result.Status, result.Error, tt.status, tt.want)
			}
			if _, err := os.Stat(meta); !os.IsNotExist(err) {
				t.Errorf("pi was launched: %v", err)
			}
		})
	}
}

func TestWorkerThatCannotStartPiIsUnavailable(t *testing.T) {
	run := func(t *testing.T, executable string) WorkerResult {
		t.Helper()
		result := New(executable).Run(context.Background(), WorkerRequest{
			Model:          "acme/m-1",
			Prompt:         "go",
			Workspace:      t.TempDir(),
			OnProcessStart: func(int, int) { t.Error("observer called for a process that never started") },
		})
		if result.Status != StatusUnavailable {
			t.Errorf("status = %q, want unavailable", result.Status)
		}
		return result
	}
	t.Run("missing executable", func(t *testing.T) {
		result := run(t, filepath.Join(t.TempDir(), "does-not-exist"))
		if !strings.HasPrefix(result.Error, "start pi: ") {
			t.Errorf("error = %q, want prefix %q", result.Error, "start pi: ")
		}
	})
	t.Run("missing temporary directory", func(t *testing.T) {
		workspace := t.TempDir()
		t.Setenv("TMPDIR", filepath.Join(workspace, "missing"))
		_, want := newWorkerProcess(fakePiBin, workspace)
		if want == nil {
			t.Skip("the temporary directory does not come from TMPDIR here")
		}
		result := New(fakePiBin).Run(context.Background(), WorkerRequest{Model: "acme/m-1", Prompt: "go", Workspace: workspace})
		if result.Status != StatusUnavailable || result.Error != want.Error() {
			t.Errorf("result = (%q, %q), want unavailable %q", result.Status, result.Error, want)
		}
	})
}

func TestWorkerHeartbeatCoversSetupAndStopsBeforeTheFinalStatus(t *testing.T) {
	clock := &fakeClock{t: time.Unix(0, 0)}
	var out bytes.Buffer
	sink := newDebugSinkWithClock(&out, clock.t, clock.now)
	// Unbuffered ticks: a send succeeds only while the heartbeat loop waits.
	timer := &deterministicHeartbeatTimer{
		ticks:  make(chan time.Time),
		resets: make(chan time.Duration, 64),
		stops:  make(chan struct{}, 1),
	}
	sink.newHeartbeatTimer = func(time.Duration) debugTimer { return timer }

	result, _ := runScripted(t, context.Background(), New(fakePiBin), answerScript("done"), WorkerRequest{
		Debug: sink,
		// Runs after the heartbeat started and before the first request.
		OnProcessStart: func(int, int) {
			clock.advance(debugHeartbeatInterval)
			timer.ticks <- clock.now()
			<-timer.resets
		},
	})

	if result.Status != StatusCompleted {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
	select {
	case timer.ticks <- clock.now():
		t.Error("heartbeat loop still running after Run")
	default:
	}
	bodies := debugBodies(t, out.String())
	beat := slices.IndexFunc(bodies, func(body string) bool { return strings.Contains(body, "phase=waiting-for-pi") })
	prompt := slices.IndexFunc(bodies, func(body string) bool { return strings.Contains(body, "rpc=prompt") })
	if beat < 0 || beat > prompt {
		t.Errorf("heartbeat at line %d, prompt at line %d, want a heartbeat during setup", beat, prompt)
	}
	if last := bodies[len(bodies)-1]; !strings.HasPrefix(last, "worker=1 status=completed total=") {
		t.Errorf("last line = %q, want the final status", last)
	}
}

func TestWorkerReportsSpendAndActivityOfAFailedRun(t *testing.T) {
	zero := `{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}}`
	spent := `{"input":900,"output":60,"cacheRead":100,"cacheWrite":4,"cacheWrite1h":2,"reasoning":120,"totalTokens":1084,"cost":{"input":0.009,"output":0.003,"cacheRead":0.001,"cacheWrite":0.0002,"total":0.0132}}`
	warmFirst := `{"input":245,"output":1,"cacheRead":2048,"cacheWrite":0,"totalTokens":2294,"cost":{"input":0.5,"output":0.25,"cacheRead":0.125,"cacheWrite":0,"total":0.875}}`
	warmSecond := `{"input":100,"output":2,"cacheRead":1024,"cacheWrite":4,"totalTokens":1130,"cost":{"input":0.25,"output":0.0625,"cacheRead":0.0625,"cacheWrite":0.125,"total":0.5}}`
	update := func(usage, subtype string) script.Step {
		return emit(`{"type":"message_update","usage":` + usage + `,"assistantMessageEvent":{"type":"` + subtype + `","contentIndex":0}}`)
	}
	scripted := modelScript(settledTurn(
		assistantStart,
		update(zero, "text_start"),
		emit(`{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash"}`),
		emit(`{"type":"tool_execution_end","toolCallId":"c1","toolName":"bash","isError":false}`),
		update(spent, "text_end"),
		assistantEnd("go", "", ""),
		script.Step{Event: warmEntry(warmFirst).Raw},
		script.Step{Event: warmEntry(warmSecond).Raw},
	)...)
	scripted.Triggers["get_last_assistant_text"] = []script.Step{replyError("model error")}

	var last Activity
	result, _ := runScripted(t, context.Background(), New(fakePiBin), scripted, WorkerRequest{
		OnActivity: func(_ int, activity Activity) { last = activity },
	})

	if result.Status != StatusFailed || result.Error != "task failed: get_last_assistant_text: model error" {
		t.Errorf("result = (%q, %q), want the rejected text read", result.Status, result.Error)
	}
	cacheWrite1h, reasoning := 2, 120
	wantUsage := &Usage{
		Input: 900, Output: 60, CacheRead: 100, CacheWrite: 4, TotalTokens: 1084,
		CacheWrite1h: &cacheWrite1h, Reasoning: &reasoning,
		Cost: UsageCost{Input: 0.009, Output: 0.003, CacheRead: 0.001, CacheWrite: 0.0002, Total: 0.0132},
	}
	if !reflect.DeepEqual(result.Usage, wantUsage) {
		t.Errorf("usage = %#v, want %#v", result.Usage, wantUsage)
	}
	wantWarm := &Usage{
		Input: 345, Output: 3, CacheRead: 3072, CacheWrite: 4, TotalTokens: 3424,
		Cost: UsageCost{Input: 0.75, Output: 0.3125, CacheRead: 0.1875, CacheWrite: 0.125, Total: 1.375},
	}
	if !reflect.DeepEqual(result.CacheWarmUsage, wantWarm) {
		t.Errorf("cacheWarmUsage = %#v, want %#v", result.CacheWarmUsage, wantWarm)
	}
	// Only the tool start gets past the throttle after the first report.
	if last.ToolCalls != 1 || last.LastTool != "bash" {
		t.Errorf("last activity = %+v, want one bash call", last)
	}
}
