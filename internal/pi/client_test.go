package pi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/piversion"
	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
)

// streamClient reads frames as Pi's stdout and discards what it writes. Its
// request ids are r1, r2 and so on.
func streamClient(t *testing.T, handler eventHandler, frames ...string) *rpcClient {
	t.Helper()
	stream := ""
	if len(frames) > 0 {
		stream = strings.Join(frames, "\n") + "\n"
	}
	client := newRPCClient(io.Discard, io.NopCloser(strings.NewReader(stream)), handler, nil)
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// accepted is a success response, without data when data is "".
func accepted(id, command, data string) string {
	frame := `{"type":"response","id":"` + id + `","command":"` + command + `","success":true`
	if data != "" {
		frame += `,"data":` + data
	}
	return frame + "}"
}

func rejected(id, command, reason string) string {
	return `{"type":"response","id":"` + id + `","command":"` + command + `","success":false,"error":"` + reason + `"}`
}

const settledFrame = `{"type":"agent_settled"}`

type recordingHandler struct {
	types []string
}

func (h *recordingHandler) OnEvent(event rpcEvent) error {
	h.types = append(h.types, event.Type)
	return nil
}

// rpcCalls makes one request of each type and returns what the client read.
var rpcCalls = map[string]func(context.Context, *rpcClient) (any, error){
	"get_available_models": func(ctx context.Context, c *rpcClient) (any, error) { return c.GetAvailableModels(ctx) },
	"set_model": func(ctx context.Context, c *rpcClient) (any, error) {
		return nil, c.SetModel(ctx, "acme", "m-1")
	},
	"get_available_thinking_levels": func(ctx context.Context, c *rpcClient) (any, error) {
		return c.GetAvailableThinkingLevels(ctx)
	},
	"set_thinking_level": func(ctx context.Context, c *rpcClient) (any, error) {
		return nil, c.SetThinkingLevel(ctx, ThinkingMax)
	},
	"get_state": func(ctx context.Context, c *rpcClient) (any, error) { return c.GetState(ctx) },
	"prompt":    func(ctx context.Context, c *rpcClient) (any, error) { return nil, c.Prompt(ctx, "hello") },
	"steer":     func(ctx context.Context, c *rpcClient) (any, error) { return nil, c.Steer(ctx, "change direction") },
	"abort":     func(ctx context.Context, c *rpcClient) (any, error) { return nil, c.Abort(ctx) },
	"get_last_assistant_text": func(ctx context.Context, c *rpcClient) (any, error) {
		return c.GetLastAssistantText(ctx)
	},
}

func TestClientReadsResponseData(t *testing.T) {
	levels := []ThinkingLevel{ThinkingOff, ThinkingMinimal, ThinkingLow, ThinkingMedium, ThinkingHigh, ThinkingXHigh, ThinkingMax}
	model := ModelProjection{Provider: "acme", ID: "m-1"}
	tests := []struct {
		name, command, data string
		want                any
	}{
		{"empty catalog", "get_available_models", `{"models":[]}`, []ModelProjection{}},
		{"set_model with extra fields", "set_model", `{"provider":"acme","id":"m-1","label":"ignored"}`, nil},
		{"every thinking level", "get_available_thinking_levels", `{"levels":["off","minimal","low","medium","high","xhigh","max"]}`, levels},
		{"thinking change", "set_thinking_level", "", nil},
		{
			"state with extra fields", "get_state",
			`{"model":{"provider":"acme","id":"m-1","ignored":true},"thinkingLevel":"high","isStreaming":false}`,
			sessionState{Model: model, ThinkingLevel: ThinkingHigh},
		},
		{
			"state with a session file", "get_state",
			`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"high","sessionFile":"/tmp/s.jsonl"}`,
			sessionState{Model: model, ThinkingLevel: ThinkingHigh, SessionFile: "/tmp/s.jsonl"},
		},
		{"steer", "steer", "", nil},
		{"abort", "abort", "", nil},
		{"final text", "get_last_assistant_text", `{"text":"final answer"}`, "final answer"},
		{"null text", "get_last_assistant_text", `{"text":null}`, ""},
		// Pi drops the key when there is no assistant text.
		{"omitted text", "get_last_assistant_text", `{}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := streamClient(t, nil, accepted("r1", tt.command, tt.data))
			got, err := rpcCalls[tt.command](context.Background(), client)
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("%s = (%#v, %v), want %#v", tt.command, got, err, tt.want)
			}
		})
	}
}

func TestClientRejectsInvalidResponseData(t *testing.T) {
	tests := map[string][]string{
		"get_available_models": {
			"", "null", `{}`, `{"models":null}`, `[]`, `"catalog"`, `7`,
			`{"models":{}}`, `{"models":"x"}`, `{"models":7}`,
		},
		"set_model": {
			"", "null", `[]`, `"model"`, `7`,
			`{"id":"m-1"}`, `{"provider":null,"id":"m-1"}`, `{"provider":7,"id":"m-1"}`, `{"provider":{},"id":"m-1"}`,
			`{"provider":"acme"}`, `{"provider":"acme","id":null}`, `{"provider":"acme","id":7}`,
			`{"provider":"other","id":"m-1"}`, `{"provider":"acme","id":"m-2"}`,
		},
		"get_available_thinking_levels": {
			"", "null", `{}`, `{"levels":null}`, `[]`, `{"levels":{}}`, `{"levels":"max"}`,
			`{"levels":[7]}`, `{"levels":["ultra"]}`, `{"levels":["max","max"]}`,
		},
		"get_state": {
			"", "null", `[]`,
			`{"thinkingLevel":"high"}`,
			`{"model":null,"thinkingLevel":"high"}`,
			`{"model":{"id":"m-1"},"thinkingLevel":"high"}`,
			`{"model":{"provider":"acme"},"thinkingLevel":"high"}`,
			`{"model":{"provider":"ac/me","id":"m-1"},"thinkingLevel":"high"}`,
			`{"model":{"provider":"acme","id":"m-1"}}`,
			`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":null}`,
			`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"ultra"}`,
			`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":7}`,
			`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"high","sessionFile":7}`,
		},
		"get_last_assistant_text": {"", "null", `{"text":7}`, `[]`, `"text"`},
	}
	for command, invalid := range tests {
		for _, data := range invalid {
			t.Run(command+" "+data, func(t *testing.T) {
				client := streamClient(t, nil, accepted("r1", command, data))
				_, err := rpcCalls[command](context.Background(), client)
				var protocolErr *ProtocolError
				if !errors.As(err, &protocolErr) {
					t.Errorf("error = %v, want a protocol error", err)
				}
			})
		}
	}
}

func TestClientRejectionsAreTypedErrors(t *testing.T) {
	tests := []struct{ command, reason, want string }{
		{"get_available_models", "boom", "pi not ready: get_available_models: boom"},
		{"set_model", "boom", "pi not ready: set_model: boom"},
		{"get_available_thinking_levels", "boom", "pi not ready: get_available_thinking_levels: boom"},
		// The thinking rejection carries no upstream detail.
		{"set_thinking_level", "SECRET-UPSTREAM-DETAIL", "thinking level rejected: max"},
		{"get_state", "boom", "pi not ready: get_state: boom"},
		{"prompt", "boom", "task failed: prompt: boom"},
		{"steer", "boom", "task failed: steer: boom"},
		{"abort", "boom", "task failed: abort: boom"},
		{"get_last_assistant_text", "boom", "task failed: get_last_assistant_text: boom"},
		{"prompt", "", "task failed: prompt: pi returned no error detail"},
	}
	for _, tt := range tests {
		t.Run(tt.command+" "+tt.reason, func(t *testing.T) {
			client := streamClient(t, nil, rejected("r1", tt.command, tt.reason))
			_, err := rpcCalls[tt.command](context.Background(), client)
			if err == nil || err.Error() != tt.want {
				t.Errorf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestClientFailsOnABadStream(t *testing.T) {
	const state = `{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"high"}`
	tests := []struct {
		name     string
		frames   []string
		settling bool // the frame arrives while a turn is awaited
		want     string
	}{
		{name: "not JSON", frames: []string{"{not json"}, want: "protocol error: malformed frame: "},
		{name: "no type", frames: []string{"{}"}, want: "protocol error: frame missing type"},
		{name: "null", frames: []string{"null"}, want: "protocol error: frame missing type"},
		{name: "response without a type", frames: []string{`{"success":true}`}, want: "protocol error: frame missing type"},
		{
			name:   "malformed response",
			frames: []string{`{"type":"response","id":"r1","command":"get_state","success":"yes"}`},
			want:   "protocol error: malformed response frame: ",
		},
		{
			name:   "response without success",
			frames: []string{`{"type":"response","id":"r1","command":"get_state"}`},
			want:   "protocol error: response missing success field",
		},
		{
			name:   "unknown request id",
			frames: []string{accepted("wrong-1", "get_state", state)},
			want:   `protocol error: response for unknown request id "wrong-1" (expected "r1")`,
		},
		{
			name:   "another command",
			frames: []string{accepted("r1", "prompt", state)},
			want:   `protocol error: response command "prompt" does not match request type "get_state"`,
		},
		{name: "empty record", frames: []string{""}, want: "protocol error: empty frame"},
		{
			name:   "oversized record",
			frames: []string{strings.Repeat("x", maxFrameBytes+16)},
			want:   "protocol error: oversized rpc frame (limit 8388608 bytes)",
		},
		{name: "end of stream", want: "pi rpc stream failed"},
		{
			name: "response while settling", settling: true,
			frames: []string{accepted("r1", "prompt", ""), accepted("r1", "prompt", "")},
			want:   "protocol error: unexpected response while waiting for agent_settled",
		},
		{
			// The text names the stream and carries neither the prompt nor EOF.
			name: "end of stream while settling", settling: true,
			frames: []string{accepted("r1", "prompt", "")},
			want:   "pi rpc stream failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := streamClient(t, nil, tt.frames...)
			var err error
			if tt.settling {
				if err := client.Prompt(context.Background(), "SECRET-PROMPT"); err != nil {
					t.Fatalf("Prompt = %v", err)
				}
				err = client.WaitSettled(context.Background())
			} else {
				_, err = client.GetState(context.Background())
			}
			var protocolErr *ProtocolError
			var transportErr *transportError
			typed := errors.As(err, &protocolErr) || errors.As(err, &transportErr)
			if !typed || !strings.HasPrefix(err.Error(), tt.want) {
				t.Errorf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestClientDeliversEventsUntilTheTurnSettles(t *testing.T) {
	large := strings.Repeat("x", 1<<20+1)
	handler := &recordingHandler{}
	client := streamClient(t, handler,
		`{"type":"agent_start"}`,
		accepted("r1", "prompt", ""),
		`{"type":"agent_end","messages":[],"willRetry":false}`,
		`{"type":"tool_execution_end","toolName":"read","result":"`+large+`"}`,
		settledFrame,
		accepted("r2", "get_last_assistant_text", `{"text":"`+large+`"}`),
	)

	if err := client.Prompt(context.Background(), "hello"); err != nil {
		t.Fatalf("Prompt = %v", err)
	}
	if err := client.WaitSettled(context.Background()); err != nil {
		t.Fatalf("WaitSettled = %v", err)
	}
	// agent_end is not the end of a turn.
	want := []string{"agent_start", "agent_end", "tool_execution_end", "agent_settled"}
	if !slices.Equal(handler.types, want) {
		t.Errorf("events = %v, want %v", handler.types, want)
	}
	if text, err := client.GetLastAssistantText(context.Background()); err != nil || text != large {
		t.Errorf("GetLastAssistantText = (%d bytes, %v), want %d bytes", len(text), err, len(large))
	}
}

func TestClientEachPromptWaitsForItsOwnSettlement(t *testing.T) {
	client := streamClient(t, nil,
		settledFrame,
		accepted("r1", "get_available_models", `{"models":[]}`),
		accepted("r2", "prompt", ""),
		settledFrame,
		accepted("r3", "prompt", ""),
	)
	ctx := context.Background()
	if _, err := client.GetAvailableModels(ctx); err != nil {
		t.Fatalf("GetAvailableModels = %v", err)
	}
	for turn, want := range []string{"<nil>", "pi rpc stream failed"} {
		if err := client.Prompt(ctx, "hello"); err != nil {
			t.Fatalf("Prompt = %v", err)
		}
		if got := fmt.Sprint(client.WaitSettled(ctx)); got != want {
			t.Errorf("turn %d: WaitSettled = %q, want %q", turn+1, got, want)
		}
	}
}

// pumpBlockingReader is a stream with nothing to read until it is closed.
type pumpBlockingReader struct {
	started, unblock     chan struct{}
	startOnce, closeOnce sync.Once
}

func (r *pumpBlockingReader) Read([]byte) (int, error) {
	r.startOnce.Do(func() { close(r.started) })
	<-r.unblock
	return 0, io.ErrClosedPipe
}

func (r *pumpBlockingReader) Close() error {
	r.closeOnce.Do(func() { close(r.unblock) })
	return nil
}

func TestClientCloseStopsThePumpAndEndsAWait(t *testing.T) {
	tests := map[string]func(*rpcClient) error{
		"WaitSettled": func(c *rpcClient) error { return c.WaitSettled(context.Background()) },
		"WaitSettledControlled": func(c *rpcClient) error {
			return c.WaitSettledControlled(context.Background(), nil)
		},
	}
	for name, wait := range tests {
		t.Run(name, func(t *testing.T) {
			reader := &pumpBlockingReader{started: make(chan struct{}), unblock: make(chan struct{})}
			client := newRPCClient(io.Discard, reader, nil, nil)
			<-reader.started
			done := make(chan error, 1)
			go func() { done <- wait(client) }()

			for range 2 {
				if err := client.Close(); err != nil {
					t.Fatalf("Close = %v", err)
				}
			}

			select {
			case err := <-done:
				var transportErr *transportError
				if !errors.As(err, &transportErr) {
					t.Errorf("%s = %v, want a transport error", name, err)
				}
			case <-time.After(time.Second):
				t.Errorf("%s did not return after Close", name)
			}
		})
	}
}

type closedPipeWriter struct{}

func (closedPipeWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// A transport failure before the catalog arrives points at the installation,
// and carries nothing Pi wrote to stderr.
func TestClientStartupFailureIsReadinessError(t *testing.T) {
	want := "pi not ready: pi exited before returning the model catalog; verify Pi " +
		piversion.VerifiedVersion + " compatibility and provider login"
	tests := map[string]func(*testing.T) *rpcClient{
		"read fails": func(t *testing.T) *rpcClient {
			t.Setenv("FAKEPI_STDERR", "FAKEPI-STDERR-SECRET")
			proc := startScriptedPi(t, &script.Script{Triggers: map[string][]script.Step{
				"get_available_models": {{Exit: true}},
			}})
			return newRPCClient(proc.Stdin(), proc.Stdout(), nil, nil)
		},
		"write fails": func(*testing.T) *rpcClient {
			return newRPCClient(closedPipeWriter{}, io.NopCloser(strings.NewReader("")), nil, nil)
		},
	}
	for name, open := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := open(t).GetAvailableModels(context.Background())
			if err == nil || err.Error() != want {
				t.Errorf("GetAvailableModels = %v, want %q", err, want)
			}
		})
	}
}

func TestClientRefusedRequestsWriteNothing(t *testing.T) {
	var wire bytes.Buffer
	client := newRPCClient(&wire, io.NopCloser(strings.NewReader("")), nil, nil)
	defer client.Close()
	tests := []struct {
		name string
		call func() error
		want string
	}{
		{"empty steer", func() error { return client.Steer(context.Background(), "") }, "task failed: steer message must be non-empty"},
		{"steer after cancel", func() error { return client.Steer(cancelledContext(), "change") }, "context canceled"},
		{"abort after cancel", func() error { return client.Abort(cancelledContext()) }, "context canceled"},
		{"unknown thinking level", func() error { return client.SetThinkingLevel(context.Background(), "ultra") }, `invalid thinking level "ultra"`},
	}
	for _, tt := range tests {
		if err := tt.call(); err == nil || err.Error() != tt.want {
			t.Errorf("%s: error = %v, want %q", tt.name, err, tt.want)
		}
	}
	if wire.Len() != 0 {
		t.Errorf("refused requests reached the wire: %q", wire.String())
	}
}
