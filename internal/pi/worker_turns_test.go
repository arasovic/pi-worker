package pi

import (
	"bytes"
	"context"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
)

const upstreamSecret = "UPSTREAM-ERROR-SECRET"

// turnRequests is the request log of a run that submitted n prompts.
func turnRequests(n int) string {
	return handshakeRequests + strings.Repeat(" prompt get_last_assistant_text", n)
}

func TestWorkerContinuesUntilATurnAnswers(t *testing.T) {
	spend := func(input, output, cost string) script.Step {
		return emit(`{"type":"message_update","usage":{"input":` + input + `,"output":` + output + `,"totalTokens":0,"cost":{"total":` + cost + `}},"assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"partial"}}`)
	}
	answer := settledTurn(assistantStart, spend("20", "8", "0.002"), assistantEnd("final answer", "stop", ""))
	thinking := `"role":"assistant","content":[{"type":"thinking","thinking":"..."}]`
	tests := []struct {
		name  string
		first []script.Step
		reply string // get_last_assistant_text after the first turn
	}{
		{
			name:  "error stop",
			first: settledTurn(assistantStart, spend("10", "5", "0.001"), assistantEnd("partial evidence", "error", upstreamSecret)),
			reply: "first turn text",
		},
		{
			name:  "empty turn",
			first: settledTurn(assistantStart, spend("10", "5", "0.001"), assistantEnd("", "stop", "")),
		},
		{
			// Pi can answer with an older reply when the newest message has no
			// text.
			name: "cut off without text after narration",
			first: settledTurn(
				assistantStart,
				spend("10", "5", "0.001"),
				assistantEnd("interim narration", "toolUse", ""),
				emit(`{"type":"message_start","message":{`+thinking+`}}`),
				emit(`{"type":"message_end","message":{`+thinking+`,"stopReason":"length"}}`),
			),
			reply: "interim narration",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scripted := modelScript()
			scripted.TriggerSequences["prompt"] = [][]script.Step{tt.first, answer}
			scripted.TriggerSequences["get_last_assistant_text"] = [][]script.Step{{textReply(tt.reply)}, {textReply("final answer")}}
			var out bytes.Buffer

			result, requests := runScripted(t, context.Background(), New(fakePiBin), scripted, WorkerRequest{Debug: NewDebugSink(&out)})

			usage := result.Usage
			result.Usage = nil
			want := WorkerResult{
				Status: StatusCompleted, Model: "acme/m-1", ThinkingLevel: ThinkingMedium, Explanation: "final answer",
				ContinuationAttempts: 1,
				Warning:              "continuation succeeded on attempt 1/2 after a turn that ended without a final answer",
			}
			if !reflect.DeepEqual(result, want) {
				t.Errorf("result = %#v, want %#v", result, want)
			}
			// Spend adds up over the failed turn and the continuation.
			if usage == nil || usage.Input != 30 || usage.Output != 13 || math.Abs(usage.Cost.Total-0.003) > 1e-9 {
				t.Errorf("usage = %#v, want input 30, output 13, cost 0.003", usage)
			}
			if requests != turnRequests(2) {
				t.Errorf("requests = %q, want %q", requests, turnRequests(2))
			}
			if got := strings.Count(out.String(), "phase=continuation attempt=1"); got != 1 {
				t.Errorf("continuation lines = %d, want 1:\n%s", got, out.String())
			}
			if strings.Contains(out.String(), upstreamSecret) {
				t.Errorf("debug output carries the upstream error:\n%s", out.String())
			}
		})
	}
}

func TestWorkerStopsWhenContinuingCannotHelp(t *testing.T) {
	empty := settledTurn(assistantStart, assistantEnd("", "stop", ""))
	errored := settledTurn(assistantStart, textDelta("partial evidence"), assistantEnd("partial evidence", "error", upstreamSecret))
	silent := settledTurn() // settles without a new assistant message
	failed := "upstream/model turn ended with an error: " + upstreamSecret
	tests := []struct {
		name    string
		turns   [][]script.Step
		reply   string
		want    string
		partial string
		retries int
	}{
		{"empty turn repeats", [][]script.Step{empty, silent}, "", "agent settled without producing final text", "", 1},
		{"no message and no text", [][]script.Step{silent, silent}, "", "agent settled without producing final text", "", 1},
		{"error stop without a newer message", [][]script.Step{errored, silent}, "older text", failed, "partial evidence", 1},
		{
			"error stop without an error message",
			[][]script.Step{settledTurn(assistantStart, textDelta("partial evidence"), assistantEnd("partial evidence", "error", "")), silent},
			"older text", "upstream/model turn ended with an error", "partial evidence", 1,
		},
		{"error stop on every turn", [][]script.Step{errored, errored, errored}, "older text", failed, "partial evidence", 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scripted := modelScript()
			scripted.TriggerSequences["prompt"] = tt.turns
			scripted.Triggers["get_last_assistant_text"] = []script.Step{textReply(tt.reply)}
			var out bytes.Buffer

			result, requests := runScripted(t, context.Background(), New(fakePiBin), scripted, WorkerRequest{Debug: NewDebugSink(&out)})

			attempt := "1/2"
			if tt.retries == 2 {
				attempt = "2/2"
			}
			want := WorkerResult{
				Status: StatusFailed, Model: "acme/m-1", ThinkingLevel: ThinkingMedium, Error: tt.want,
				PartialExplanation:   tt.partial,
				ContinuationAttempts: tt.retries,
				Warning:              "continuation attempt " + attempt + " after a turn that ended without a final answer; the run still ended without a final answer",
			}
			if !reflect.DeepEqual(result, want) {
				t.Errorf("result = %#v, want %#v", result, want)
			}
			if wantRequests := turnRequests(tt.retries + 1); requests != wantRequests {
				t.Errorf("requests = %q, want %q", requests, wantRequests)
			}
			if got := strings.Count(out.String(), "phase=continuation"); got != tt.retries {
				t.Errorf("continuation lines = %d, want %d:\n%s", got, tt.retries, out.String())
			}
			if strings.Contains(out.String(), upstreamSecret) {
				t.Errorf("debug output carries the upstream error:\n%s", out.String())
			}
		})
	}
}

func TestWorkerDoesNotContinueACancelledRun(t *testing.T) {
	scripted := modelScript(settledTurn(assistantStart, assistantEnd("partial evidence", "error", upstreamSecret))...)
	scripted.Triggers["get_last_assistant_text"] = []script.Step{textReply("older text")}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	result, requests := runScripted(t, ctx, New(fakePiBin), scripted, WorkerRequest{
		Debug: NewDebugSink(cancelOnLine{"rpc=get_last_assistant_text status=completed", cancel}),
	})

	if result.Status != StatusCancelled || result.ContinuationAttempts != 0 || result.Warning != "" {
		t.Errorf("result = %#v, want cancelled with no continuation", result)
	}
	if requests != runRequests {
		t.Errorf("requests = %q, want %q", requests, runRequests)
	}
}

func TestWorkerKeepsTheTextOfATurnPiDidNotFinish(t *testing.T) {
	scripted := modelScript(reply(""), assistantStart, textDelta("half done"), script.Step{Exit: true})

	result, _ := runScripted(t, context.Background(), New(fakePiBin), scripted, WorkerRequest{})

	want := WorkerResult{
		Status: StatusError, Model: "acme/m-1", ThinkingLevel: ThinkingMedium,
		Error: "worker failure: pi rpc stream failed", PartialExplanation: "half done",
	}
	if !reflect.DeepEqual(result, want) {
		t.Errorf("result = %#v, want %#v", result, want)
	}
}

func TestWorkerCancellationSkipsTheWrapUpAndCleansUp(t *testing.T) {
	for name, keep := range map[string]bool{"temporary session": false, "kept transcript": true} {
		t.Run(name, func(t *testing.T) {
			meta := filepath.Join(t.TempDir(), "meta.json")
			t.Setenv("FAKEPI_META", meta)
			dir, transcript := "", ""
			if keep {
				dir = newTranscriptDir(t)
				transcript = filepath.Join(dir, "fakepi-session.jsonl")
			}
			// A deadline, so that only the cancellation can rule the wrap-up out.
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			result, requests := runScripted(t, ctx, New(fakePiBin), modelScript(reply("")), WorkerRequest{
				TranscriptDir: dir,
				Debug:         NewDebugSink(cancelOnLine{"rpc=prompt status=completed", cancel}),
			})

			want := WorkerResult{
				Status: StatusCancelled, Model: "acme/m-1", ThinkingLevel: ThinkingMedium,
				Error: "cancelled: context canceled", Transcript: transcript,
			}
			if !reflect.DeepEqual(result, want) {
				t.Errorf("result = %#v, want %#v", result, want)
			}
			if wantRequests := handshakeRequests + " prompt"; requests != wantRequests {
				t.Errorf("requests = %q, want %q", requests, wantRequests)
			}
			session := sessionDirFromMeta(t, meta)
			if keep {
				if _, err := os.Stat(transcript); err != nil || session != dir {
					t.Errorf("session directory = %q, transcript: %v, want it kept in %q", session, err, dir)
				}
			} else if _, err := os.Stat(session); !os.IsNotExist(err) {
				t.Errorf("session directory left behind: %v", err)
			}
		})
	}
}
