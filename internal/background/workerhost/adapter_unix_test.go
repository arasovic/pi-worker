//go:build darwin || linux

package workerhost

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/runlog"
	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
)

// One run carries the request to Pi and every report back.
func TestAdapterRunsATaskInAHost(t *testing.T) {
	checkLeaks := leakCheck(t)
	runDir := filepath.Join(t.TempDir(), "20260930T120000Z-1")
	if err := os.Mkdir(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	a := servingAdapter(t)
	a.config.RunDir = runDir
	a.config.DebugLog, a.config.DebugStart = filepath.Join(runDir, runlog.DebugLogFileName), time.Now().UTC()

	sc := bgtest.HappyPath("adapter answer")
	retryOnce(sc)
	ok := func(data string) []script.Step {
		return []script.Step{{Response: &script.Response{Success: true, Data: json.RawMessage(data)}}}
	}
	sc.TriggerSequences["get_state"] = [][]script.Step{
		ok(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"medium"}`),
		ok(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"max"}`),
	}
	sc.Triggers["get_available_thinking_levels"] = ok(`{"levels":["off","medium","max"]}`)
	sc.Triggers["set_thinking_level"] = ok(`{}`)
	tool := []script.Step{
		{Event: json.RawMessage(`{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash"}`)},
		{Event: json.RawMessage(`{"type":"tool_execution_end","toolCallId":"c1","toolName":"bash","isError":false}`)},
	}
	sc.Triggers["prompt"] = slices.Insert(sc.Triggers["prompt"], 2, tool...)
	logPath := bgtest.UseFakePi(t, sc)
	metaPath := filepath.Join(t.TempDir(), "meta.json")
	t.Setenv("FAKEPI_META", metaPath)

	req := adapterRequest(t.TempDir())
	req.WorkerID, req.ThinkingLevel = 4, pi.ThinkingMax
	var pids []int
	sawTool := false
	req.OnProcessStart = func(workerID, pid int) {
		if workerID != 4 || pid <= 0 {
			t.Errorf("process start of worker %d, pid %d", workerID, pid)
		}
		pids = append(pids, pid)
	}
	req.OnActivity = func(workerID int, activity pi.Activity) {
		sawTool = sawTool || (workerID == 4 && activity.ToolCalls == 1 && activity.LastTool == "bash")
	}
	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	defer cancel()
	result := a.Run(ctx, req)

	transcript := filepath.Join(runDir, "worker-4", "fakepi-session.jsonl")
	if result.Status != pi.StatusCompleted || result.Explanation != "adapter answer" || result.Model != "acme/m-1" ||
		result.RequestedThinkingLevel != pi.ThinkingMax || result.Warning != retryWarning || result.Transcript != transcript {
		t.Fatalf("result = %+v", result)
	}
	if len(pids) != 2 || pids[0] == pids[1] || !sawTool {
		t.Errorf("pids = %v, tool activity = %v, want two pids and the bash call", pids, sawTool)
	}
	if types := bgtest.RequestLog(logPath); !slices.Contains(types, "set_thinking_level") {
		t.Errorf("Pi requests = %v, want the thinking level set", types)
	}
	var meta struct {
		Argv []string `json:"argv"`
		Cwd  string   `json:"cwd"`
	}
	data, err := os.ReadFile(metaPath)
	if err == nil {
		err = json.Unmarshal(data, &meta)
	}
	if err != nil || meta.Cwd != req.Workspace {
		t.Errorf("Pi ran in %q, %v, want %q", meta.Cwd, err, req.Workspace)
	}
	// Nothing of the task is visible in Pi's argv.
	for _, arg := range meta.Argv {
		if arg == req.Prompt || arg == req.Model || arg == string(req.ThinkingLevel) || arg == req.Workspace {
			t.Errorf("Pi argv %q holds %q", meta.Argv, arg)
		}
	}
	if info, err := os.Stat(filepath.Dir(transcript)); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("transcript directory = %v, %v, want mode 0700", info, err)
	}
	if info, err := os.Stat(a.config.DebugLog); err != nil || info.Size() == 0 {
		t.Errorf("debug log = %v, %v, want lines", info, err)
	}
	checkLeaks()
}

// The shipped binary is what serves the role for users.
func TestShippedBinaryServesAsAHost(t *testing.T) {
	a := NewAdapter(Config{RoleExecutable: bgtest.PiWorker(t), PiExecutable: bgtest.FakePi(t)})
	bgtest.UseFakePi(t, bgtest.HappyPath("production answer"))
	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	defer cancel()
	result := a.Run(ctx, adapterRequest(t.TempDir()))
	if result.Status != pi.StatusCompleted || result.Explanation != "production answer" {
		t.Fatalf("result = %+v", result)
	}
}

// A cancelled or timed-out host cleans up its own Pi and reports it.
func TestAdapterStopsARunningHost(t *testing.T) {
	for _, tc := range []struct {
		name    string
		timeout time.Duration
		cancel  bool
		status  pi.Status
		want    string
	}{
		{"cancelled", runTimeout, true, pi.StatusCancelled, "cancelled"},
		{"deadline", 2 * time.Second, false, pi.StatusTimedOut, "timed out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkLeaks := leakCheck(t)
			a := servingAdapter(t)
			bgtest.UseFakePi(t, bgtest.StuckPath())
			pidPath := filepath.Join(t.TempDir(), "pi.pid")
			t.Setenv("FAKEPI_PIDFILE", pidPath)
			ctx, cancel := context.WithTimeout(context.Background(), tc.timeout)
			defer cancel()
			done := make(chan pi.WorkerResult, 1)
			go func() { done <- a.Run(ctx, adapterRequest(t.TempDir())) }()
			piPID := bgtest.ReadPIDFile(t, pidPath)
			if tc.cancel {
				cancel()
			}
			result := awaitResult(t, done)
			if result.Status != tc.status || !strings.Contains(result.Error, tc.want) || strings.Contains(result.Error, "force-killed") {
				t.Fatalf("result = %+v, want the host's own %s result", result, tc.status)
			}
			bgtest.WaitProcessGone(t, piPID)
			checkLeaks()
		})
	}
}

// The race between cancellation and the end of the run must leave one honest
// result and nothing behind.
func TestAdapterCancelRace(t *testing.T) {
	for i := range 3 {
		checkLeaks := leakCheck(t)
		a := servingAdapter(t)
		bgtest.UseFakePi(t, bgtest.StuckPath())
		pidPath := filepath.Join(t.TempDir(), "pi.pid")
		t.Setenv("FAKEPI_PIDFILE", pidPath)
		ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
		done := make(chan pi.WorkerResult, 1)
		go func() { done <- a.Run(ctx, adapterRequest(t.TempDir())) }()
		piPID := bgtest.ReadPIDFile(t, pidPath)
		time.Sleep(time.Duration(i) * 20 * time.Millisecond)
		cancel()
		result := awaitResult(t, done)
		if result.Status != pi.StatusCancelled || strings.Contains(result.Error, "force-killed") {
			t.Fatalf("round %d: result = %+v, want cancelled", i, result)
		}
		bgtest.WaitProcessGone(t, piPID)
		checkLeaks()
	}
}

// A host that ends without a result is never a success. The error says what is
// known about its Pi.
func TestAdapterReportsAHostWithoutAResult(t *testing.T) {
	const uncertain = "its Pi cleanup outcome is uncertain"
	bigPrompt := strings.Repeat("p", 2<<20) // far above the pipe capacity
	for _, tc := range []struct {
		mode       string
		prompt     string
		cancel     bool // cancel once the host has recorded its pid
		stays      bool // the host does not exit, so the bound ends it
		unkillable bool
		status     pi.Status
		want       []string
	}{
		{mode: "crash", status: pi.StatusError,
			want: []string{"worker failure", "exited abnormally before reporting", uncertain}},
		{mode: "exit without a result", status: pi.StatusError,
			want: []string{"read worker host response: EOF; worker host exited before reporting a terminal result"}},
		{mode: "bad frame, then a result", status: pi.StatusError,
			want: []string{"decode worker host response frame", "exited before reporting"}},
		{mode: "stuck", cancel: true, stays: true, status: pi.StatusCancelled,
			want: []string{"cancelled", "force-killed", uncertain}},
		{mode: "deaf", prompt: bigPrompt, cancel: true, stays: true, status: pi.StatusCancelled,
			want: []string{"cancelled", "force-killed", uncertain}},
		{mode: "stuck", cancel: true, stays: true, unkillable: true, status: pi.StatusCancelled,
			want: []string{"could not be killed", "may still be running", uncertain}},
		{mode: "closes its response and stays", stays: true, unkillable: true, status: pi.StatusError,
			want: []string{"read worker host response", "could not be killed", "may still be running"}},
	} {
		name := tc.mode
		if tc.unkillable {
			name += ", unkillable"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv(modeEnv, tc.mode)
			pidPath := filepath.Join(t.TempDir(), "host.pid")
			t.Setenv(hostPIDEnv, pidPath)
			a := NewAdapter(Config{RoleExecutable: testExe(t), PiExecutable: "/unused/pi"})
			if tc.stays {
				a.cleanupBound = 500 * time.Millisecond
			}
			if tc.unkillable {
				makeUnkillable(t, a)
			}
			req := adapterRequest(t.TempDir())
			if tc.prompt != "" {
				req.Prompt = tc.prompt
			}
			ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
			defer cancel()
			done := make(chan pi.WorkerResult, 1)
			go func() { done <- a.Run(ctx, req) }()
			if tc.cancel {
				bgtest.ReadPIDFile(t, pidPath)
				cancel()
			}
			result := awaitResult(t, done)
			if result.Status != tc.status || result.Model != req.Model {
				t.Errorf("result = %+v, want status %s", result, tc.status)
			}
			for _, want := range tc.want {
				if !strings.Contains(result.Error, want) {
					t.Errorf("error = %q, want %q", result.Error, want)
				}
			}
		})
	}
}

// makeUnkillable makes every kill of a's host fail, and ends the host at cleanup.
func makeUnkillable(t *testing.T, a *Adapter) {
	start := a.start
	a.start = func(executable string, r roleproc.Role) (*roleproc.Process, error) {
		p, err := start(executable, r)
		if err != nil {
			return nil, err
		}
		kill := p.KillSignal
		p.KillSignal = func() error { return errors.New("forced kill failure") }
		t.Cleanup(func() {
			_ = kill()
			_ = p.Wait()
		})
		return p, nil
	}
}

func awaitResult(t *testing.T, done <-chan pi.WorkerResult) pi.WorkerResult {
	t.Helper()
	select {
	case result := <-done:
		return result
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not return")
		return pi.WorkerResult{}
	}
}

// A request the worker could never run is refused before a host exists, with
// the messages pi.Worker uses.
func TestAdapterRefusesWithoutStartingAHost(t *testing.T) {
	timed := func(d time.Duration) context.Context {
		ctx, cancel := context.WithTimeout(context.Background(), d)
		t.Cleanup(cancel)
		return ctx
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name   string
		ctx    context.Context
		edit   func(*pi.WorkerRequest)
		status pi.Status
		want   string
	}{
		{"no model", nil, func(r *pi.WorkerRequest) { r.Model = "" }, pi.StatusFailed, "model is required"},
		{"bad thinking level", nil, func(r *pi.WorkerRequest) { r.ThinkingLevel = "turbo" }, pi.StatusFailed, `invalid thinking level "turbo"`},
		{"no prompt", nil, func(r *pi.WorkerRequest) { r.Prompt = "" }, pi.StatusFailed, "prompt is required"},
		{"blank prompt", nil, func(r *pi.WorkerRequest) { r.Prompt = "  " }, pi.StatusFailed, "prompt must not be blank"},
		{"no workspace", nil, func(r *pi.WorkerRequest) { r.Workspace = "" }, pi.StatusFailed, "workspace is required"},
		{"bad model selector", nil, func(r *pi.WorkerRequest) { r.Model = "no-slash" }, pi.StatusFailed, `invalid model selector "no-slash": expected provider/model`},
		{"controls", nil, func(r *pi.WorkerRequest) { r.Controls = make(chan pi.WorkerControl) }, pi.StatusFailed, "controls are not supported"},
		{"too large", nil, func(r *pi.WorkerRequest) { r.Prompt = strings.Repeat("p", roleproc.FrameLimit+1) }, pi.StatusFailed, "exceeding the private frame limit"},
		{"no deadline", context.Background(), nil, pi.StatusFailed, "an execution deadline is required"},
		{"cancelled", cancelled, nil, pi.StatusCancelled, "cancelled: context canceled"},
		{"expired", timed(-time.Second), nil, pi.StatusTimedOut, "timed out: context deadline exceeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := NewAdapter(Config{RoleExecutable: "unused", PiExecutable: "/unused/pi"})
			a.start = func(string, roleproc.Role) (*roleproc.Process, error) {
				t.Error("a host was started")
				return nil, errors.New("unexpected")
			}
			req := adapterRequest(t.TempDir())
			if tc.edit != nil {
				tc.edit(&req)
			}
			ctx := tc.ctx
			if ctx == nil {
				ctx = timed(time.Minute)
			}
			result := a.Run(ctx, req)
			if result.Status != tc.status || !strings.Contains(result.Error, tc.want) || result.Model != req.Model {
				t.Fatalf("result = %+v, want %s with %q", result, tc.status, tc.want)
			}
		})
	}
}

func TestAdapterReportsAHostThatCannotStart(t *testing.T) {
	a := NewAdapter(Config{RoleExecutable: filepath.Join(t.TempDir(), "missing"), PiExecutable: "/unused/pi"})
	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	defer cancel()
	result := a.Run(ctx, adapterRequest(t.TempDir()))
	if result.Status != pi.StatusUnavailable || !strings.Contains(result.Error, "start worker host: start role process") {
		t.Fatalf("result = %+v, want unavailable", result)
	}
}
