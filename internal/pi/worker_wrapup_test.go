package pi

import (
	"context"
	"reflect"
	"regexp"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
)

func TestWorkingContextKeepsAReserveBeforeTheDeadline(t *testing.T) {
	tests := []struct {
		name     string
		timeout  time.Duration
		fraction int
		reserve  time.Duration
	}{
		{"a tenth", 10 * time.Minute, 0, time.Minute},
		{"capped at two minutes", time.Hour, 0, 2 * time.Minute},
		{"set fraction", 2 * time.Minute, 2, time.Minute},
		{"deadline already passed", -time.Second, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), tt.timeout)
			defer cancel()
			work, stop := (&defaultWorker{reserveFraction: tt.fraction}).workingContext(ctx)
			defer stop()
			deadline, _ := ctx.Deadline()
			early, ok := work.Deadline()
			if got := deadline.Sub(early); !ok || (got-tt.reserve).Abs() > time.Second {
				t.Errorf("reserve = %v, want about %v", got, tt.reserve)
			}
		})
	}
	work, stop := (&defaultWorker{}).workingContext(context.Background())
	defer stop()
	if _, ok := work.Deadline(); ok {
		t.Error("working context has a deadline without one on the parent")
	}
}

// spentWorker keeps the whole deadline for the wrap-up, so the working time is
// over from the start and no test has to wait for it.
func spentWorker() *defaultWorker {
	return &defaultWorker{executable: fakePiBin, reserveFraction: 1}
}

// wrapUpScript accepts the first turn without settling it and answers the
// wrap-up prompt with report.
func wrapUpScript(first []script.Step, report ...script.Step) *script.Script {
	scripted := modelScript()
	scripted.TriggerSequences["prompt"] = [][]script.Step{append([]script.Step{reply("")}, first...), report}
	// Pi settles the stopped turn before it answers the abort.
	scripted.Triggers["abort"] = []script.Step{settledStep, reply("")}
	return scripted
}

func wrapUpWarning(outcome, earlier, level string) *regexp.Regexp {
	return regexp.MustCompile("^timeout wrap-up: stopping took \\S+; " + outcome + "; earlier text: " + earlier + "; report thinking: " + level + "$")
}

func TestWorkerSpendsTheReserveOnOneReport(t *testing.T) {
	const report = "Parsed 12 files; the cache path is unfinished."
	full := settledTurn(assistantStart, textDelta(report), assistantEnd(report, "stop", ""))
	// The report streams and never settles. The tool start after it is where
	// the caller's time runs out.
	cutOff := []script.Step{reply(""), assistantStart, textDelta(report), emit(`{"type":"tool_execution_start","toolName":"read"}`)}
	earlier := []script.Step{assistantStart, textDelta("Read the config and started step 2.")}
	const asked = handshakeRequests + " prompt abort get_available_thinking_levels"
	tests := []struct {
		name     string
		first    []script.Step
		report   []script.Step
		levels   string
		reject   bool
		partial  string
		warning  *regexp.Regexp
		requests string
	}{
		{
			name: "report completed", report: full, partial: report,
			warning: wrapUpWarning("report completed after \\S+", "none", "medium"), requests: asked + " prompt",
		},
		{
			name: "no report text", report: settledTurn(),
			warning: wrapUpWarning("no report text after \\S+", "none", "medium"), requests: asked + " prompt",
		},
		{
			name: "report cut off", report: cutOff, partial: report,
			warning: wrapUpWarning("report cut off at the time limit after \\S+", "none", "medium"), requests: asked + " prompt",
		},
		{
			name: "cut off after earlier text", first: earlier, report: cutOff, partial: report,
			warning: wrapUpWarning("report cut off at the time limit after \\S+", "present", "medium"), requests: asked + " prompt",
		},
		{
			name: "report prompt rejected", report: []script.Step{replyError("prompt rejected")},
			warning: wrapUpWarning("report prompt could not be sent", "none", "medium"), requests: asked + " prompt",
		},
		{
			// Listed out of order: minimal is the lowest by reasoning effort.
			name: "thinking lowered", report: settledTurn(), levels: `"high","low","minimal","max"`,
			warning: wrapUpWarning("no report text after \\S+", "none", "minimal"), requests: asked + " set_thinking_level prompt",
		},
		{
			name: "already at the lowest level", report: settledTurn(), levels: `"medium","high"`,
			warning: wrapUpWarning("no report text after \\S+", "none", "medium"), requests: asked + " prompt",
		},
		{
			name: "lower level rejected", report: settledTurn(), levels: `"low","medium"`, reject: true,
			warning: wrapUpWarning("no report text after \\S+", "none", "medium"), requests: asked + " set_thinking_level prompt",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scripted := wrapUpScript(tt.first, tt.report...)
			if tt.levels != "" {
				scripted.Triggers["get_available_thinking_levels"] = []script.Step{reply(`{"levels":[` + tt.levels + `]}`)}
			}
			if tt.reject {
				scripted.Triggers["set_thinking_level"] = []script.Step{replyError("rejected")}
			}
			parent, expire := context.WithTimeout(context.Background(), 30*time.Second)
			defer expire()
			ctx, cancel := context.WithCancel(parent)
			defer cancel()

			result, requests := runScripted(t, ctx, spentWorker(), scripted, WorkerRequest{
				Debug: NewDebugSink(cancelOnLine{"tool=read status=started", cancel}),
			})

			if !tt.warning.MatchString(result.Warning) {
				t.Errorf("warning = %q, want %q", result.Warning, tt.warning)
			}
			result.Warning = ""
			want := WorkerResult{
				Status: StatusTimedOut, Model: "acme/m-1", ThinkingLevel: ThinkingMedium,
				Error: "timed out: context deadline exceeded", PartialExplanation: tt.partial,
			}
			if !reflect.DeepEqual(result, want) {
				t.Errorf("result = %#v, want %#v", result, want)
			}
			if requests != tt.requests {
				t.Errorf("requests = %q, want %q", requests, tt.requests)
			}
		})
	}
}

func TestWorkerReportsBeforeTheDeadline(t *testing.T) {
	const report = "Measured 40ms; the cache path is unfinished."
	scripted := wrapUpScript(nil, settledTurn(assistantStart, textDelta(report))...)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// Half the time is reserve, so scheduling delays under -race cannot eat it.
	result, _ := runScripted(t, ctx, &defaultWorker{executable: fakePiBin, reserveFraction: 2}, scripted, WorkerRequest{})

	if err := ctx.Err(); err != nil {
		t.Errorf("run outlived its deadline: %v", err)
	}
	if result.Status != StatusTimedOut || result.PartialExplanation != report {
		t.Errorf("result = %#v, want timed out with the report", result)
	}
}

func TestWorkerKeepsAnAnswerReadAfterTheWorkingTime(t *testing.T) {
	const answer = "The answer arrived in time."
	// The turn settles before the prompt response, so only the text read is
	// left when the working time is over.
	scripted := modelScript(assistantStart, assistantEnd(answer, "stop", ""), settledStep, reply(""))
	scripted.Triggers["get_last_assistant_text"] = []script.Step{textReply(answer)}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	result, _ := runScripted(t, ctx, spentWorker(), scripted, WorkerRequest{})

	if result.Status != StatusCompleted || result.Explanation != answer {
		t.Errorf("result = %#v, want the completed answer", result)
	}
}
