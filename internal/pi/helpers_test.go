package pi

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
)

// fakePiBin is the path of the fakepi helper binary built once per test run.
var fakePiBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "pi-worker-fakepi-bin-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create fakepi build directory: %v\n", err)
		os.Exit(1)
	}
	fakePiBin = filepath.Join(dir, "fakepi")
	code := 1
	if err := buildFakePi(); err != nil {
		fmt.Fprintln(os.Stderr, err)
	} else {
		code = m.Run()
	}
	os.RemoveAll(dir)
	os.Exit(code)
}

// buildFakePi builds the helper and runs it once. The first launch of a new
// binary is slow on macOS and must not count against a test's deadline.
func buildFakePi() error {
	build := exec.Command("go", "build", "-o", fakePiBin, "github.com/arasovic/pi-worker/internal/testutil/fakepi")
	if out, err := build.CombinedOutput(); err != nil {
		return fmt.Errorf("build fakepi: %v\n%s", err, out)
	}
	if out, err := exec.Command(fakePiBin, "--mode", "rpc", "--tools", "none").CombinedOutput(); err != nil {
		return fmt.Errorf("start fakepi: %v\n%s", err, out)
	}
	return nil
}

// setupFakePiEnv points fakepi at a fresh script and request log for one test
// and returns the log path. A script without a get_state answer gets acme/m-1
// at thinking=medium.
func setupFakePiEnv(t *testing.T, scriptConfig *script.Script) string {
	t.Helper()
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "script.json")
	if scriptConfig != nil {
		if scriptConfig.Triggers == nil {
			scriptConfig.Triggers = make(map[string][]script.Step)
		}
		if _, ok := scriptConfig.Triggers["get_state"]; !ok && len(scriptConfig.TriggerSequences["get_state"]) == 0 {
			scriptConfig.Triggers["get_state"] = []script.Step{stateReply("medium")}
		}
		data, err := json.Marshal(scriptConfig)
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

// reply answers the current request successfully, with data unless it is "".
func reply(data string) script.Step {
	return script.Step{Response: &script.Response{Success: true, Data: json.RawMessage(data)}}
}

func replyError(reason string) script.Step {
	return script.Step{Response: &script.Response{Error: reason}}
}

func stateReply(level string) script.Step {
	return reply(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"` + level + `"}`)
}

// textReply answers get_last_assistant_text. Pi drops the key without a text.
func textReply(text string) script.Step {
	if text == "" {
		return reply(`{}`)
	}
	return reply(fmt.Sprintf(`{"text":%q}`, text))
}

func emit(frame string) script.Step {
	return script.Step{Event: json.RawMessage(frame)}
}

var (
	assistantStart = emit(`{"type":"message_start","message":{"role":"assistant","content":[]}}`)
	settledStep    = emit(`{"type":"agent_settled"}`)
)

func textDelta(delta string) script.Step {
	return emit(fmt.Sprintf(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":%q}}`, delta))
}

// assistantEnd ends one assistant message. Empty arguments are left out.
func assistantEnd(text, stopReason, errorMessage string) script.Step {
	message := map[string]any{"role": "assistant", "content": []any{}}
	if text != "" {
		message["content"] = []any{map[string]string{"type": "text", "text": text}}
	}
	if stopReason != "" {
		message["stopReason"] = stopReason
	}
	if errorMessage != "" {
		message["errorMessage"] = errorMessage
	}
	frame, err := json.Marshal(map[string]any{"type": "message_end", "message": message})
	if err != nil {
		panic(err)
	}
	return script.Step{Event: frame}
}

// settledTurn accepts a prompt, emits events and settles.
func settledTurn(events ...script.Step) []script.Step {
	return append(append([]script.Step{reply("")}, events...), settledStep)
}

// modelScript takes the handshake for acme/m-1 and answers every prompt with
// the prompt steps.
func modelScript(prompt ...script.Step) *script.Script {
	return &script.Script{
		Triggers: map[string][]script.Step{
			"get_available_models": {reply(`{"models":[{"provider":"acme","id":"m-1"}]}`)},
			"set_model":            {reply(`{"provider":"acme","id":"m-1"}`)},
			"prompt":               prompt,
		},
		TriggerSequences: map[string][][]script.Step{},
	}
}

// answerScript completes the first turn with text.
func answerScript(text string) *script.Script {
	scripted := modelScript(settledTurn(
		emit(`{"type":"agent_start"}`),
		assistantEnd(text, "", ""),
		emit(`{"type":"turn_end","message":{},"toolResults":[]}`),
		emit(`{"type":"agent_end","messages":[],"willRetry":false}`),
	)...)
	scripted.Triggers["get_last_assistant_text"] = []script.Step{textReply(text)}
	return scripted
}

// The request types pi receives, joined by spaces.
const (
	handshakeRequests = "get_available_models set_model get_state"
	runRequests       = handshakeRequests + " prompt get_last_assistant_text"
)

// runScripted runs worker against scripted, filling an empty model, prompt and
// workspace. The request log is complete once Run returns.
func runScripted(t *testing.T, ctx context.Context, worker Worker, scripted *script.Script, req WorkerRequest) (WorkerResult, string) {
	t.Helper()
	logPath := setupFakePiEnv(t, scripted)
	if req.Model == "" {
		req.Model = "acme/m-1"
	}
	if req.Prompt == "" {
		req.Prompt = "go"
	}
	if req.Workspace == "" {
		req.Workspace = t.TempDir()
	}
	result := worker.Run(ctx, req)
	return result, strings.Join(readRequestLog(logPath), " ")
}

// cancelOnLine cancels when a debug line containing match is written, on the
// goroutine writing it, so the cancellation lands exactly there.
type cancelOnLine struct {
	match  string
	cancel context.CancelFunc
}

func (w cancelOnLine) Write(line []byte) (int, error) {
	if strings.Contains(string(line), w.match) {
		w.cancel()
	}
	return len(line), nil
}

// feed gives h every event. An event handler returns an error only for a
// protocol violation, which none of these events is.
func feed(t *testing.T, h eventHandler, stream ...rpcEvent) {
	t.Helper()
	for i, ev := range stream {
		if err := h.OnEvent(ev); err != nil {
			t.Errorf("OnEvent(frame %d, %s) = %v, want nil", i, ev.Type, err)
		}
	}
}

// startScriptedPi launches fakepi with the given script over a real piProcess.
func startScriptedPi(t *testing.T, scriptConfig *script.Script) *piProcess {
	t.Helper()
	setupFakePiEnv(t, scriptConfig)
	proc, err := newWorkerProcess(fakePiBin, t.TempDir())
	if err != nil {
		t.Fatalf("new process: %v", err)
	}
	if err := proc.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = proc.Close() })
	return proc
}

func readRequestLog(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var types []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var req struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}
		types = append(types, req.Type)
	}
	return types
}

// readPIDFile polls path until it holds a positive pid.
func readPIDFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && pid > 0 {
				return pid
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("pid file %s never became readable: %v", path, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// fakePiMeta is the launch fakepi records in FAKEPI_META.
type fakePiMeta struct {
	Argv []string          `json:"argv"`
	Cwd  string            `json:"cwd"`
	Env  map[string]string `json:"env"`
}

func readMeta(t *testing.T, path string) fakePiMeta {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var meta fakePiMeta
		data, err := os.ReadFile(path)
		if err == nil {
			if err = json.Unmarshal(data, &meta); err == nil {
				return meta
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("fakepi meta file %s never became readable: %v", path, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// sessionDirFromMeta returns the --session-dir of the launched child, so that
// cleanup checks never look at a temp directory other test binaries share.
func sessionDirFromMeta(t *testing.T, metaPath string) string {
	t.Helper()
	argv := readMeta(t, metaPath).Argv
	if i := slices.Index(argv, "--session-dir"); i >= 0 && i+1 < len(argv) {
		return argv[i+1]
	}
	t.Fatalf("fakepi meta argv has no --session-dir: %v", argv)
	return ""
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
