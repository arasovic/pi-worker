package pi

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// maxContinuationAttempts bounds the further turns taken after a turn settled
// without a final answer.
const maxContinuationAttempts = 2

// continuationPrompt is fixed text. Nothing Pi said is ever put into a prompt.
const continuationPrompt = "Your previous turn ended without a final answer. Continue the task from where you stopped without redoing completed work; if it was already complete, restate the final result."

// turnLoop takes the model turns of a started session.
type turnLoop struct {
	client   *Client
	controls <-chan WorkerControl
	report   *report
	debug    *WorkerScope
}

// run submits prompt and takes turns until one ends with a final answer, time
// runs out, or continuing cannot help. Requests go out on ctx, so a deadline
// hitting mid-request still leaves room for the wrap-up. Waiting for a turn to
// settle is bounded by work, which ends earlier.
func (t *turnLoop) run(ctx, work context.Context, prompt string) WorkerResult {
	var messagesBefore int
	for {
		if err := t.client.Prompt(ctx, prompt); err != nil {
			return classify(ctx, err)
		}
		if err := t.settle(work); err != nil {
			return t.interrupted(ctx, work, err)
		}
		text, err := t.client.GetLastAssistantText(ctx)
		if err != nil {
			return classify(ctx, err)
		}
		if t.isFinalAnswer(text) {
			return WorkerResult{Status: StatusCompleted, Explanation: text}
		}
		if err := work.Err(); err != nil {
			return t.interrupted(ctx, work, err)
		}
		// A retried turn that started no new assistant message would end the
		// same way again.
		messages := t.report.transcript.assistantMessageCount()
		stuck := t.report.continuations > 0 && messages == messagesBefore
		if stuck || t.report.continuations == maxContinuationAttempts {
			return WorkerResult{Status: StatusFailed, Error: t.stopError()}
		}
		messagesBefore = messages
		t.report.continuations++
		prompt = continuationPrompt
		t.debug.Log(debugContinuation, fmt.Sprintf("attempt=%d", t.report.continuations))
	}
}

// settle waits for the submitted turn to finish.
func (t *turnLoop) settle(ctx context.Context) error {
	if t.controls == nil {
		return t.client.WaitSettled(ctx)
	}
	return t.client.WaitSettledControlled(ctx, t.controls)
}

// isFinalAnswer reports whether the settled turn answered. Pi 1.6.0+ may
// return an older reply when the newest one is textless and unfinished (issue
// #565), and an error stop is no answer even with text.
func (t *turnLoop) isFinalAnswer(text string) bool {
	transcript := &t.report.transcript
	return !transcript.assistantError() && !transcript.latestAssistantWithoutText() && strings.TrimSpace(text) != ""
}

// stopError says why a settled turn has no final answer. Pi's own error text
// is passed on verbatim.
func (t *turnLoop) stopError() string {
	transcript := &t.report.transcript
	if !transcript.assistantError() {
		return "agent settled without producing final text"
	}
	if detail := transcript.assistantErrorMessage(); detail != "" {
		return "upstream/model turn ended with an error: " + detail
	}
	return "upstream/model turn ended with an error"
}

// interrupted ends a run whose turn did not finish in time. Only the working
// deadline, with the caller's still ahead, leaves room for a wrap-up report.
func (t *turnLoop) interrupted(ctx, work context.Context, err error) WorkerResult {
	if errors.Is(work.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		return t.wrapUp(ctx, work)
	}
	return classify(work, err)
}

// classify maps a failure onto a worker status. An ended context wins over
// whatever the RPC stream reported.
func classify(ctx context.Context, err error) WorkerResult {
	var protocolErr *ProtocolError
	var readinessErr *ReadinessError
	var modelErr *ModelUnavailableError
	var taskErr *TaskError
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return WorkerResult{Status: StatusTimedOut, Error: fmt.Sprintf("timed out: %v", err)}
	case errors.Is(ctx.Err(), context.Canceled):
		return WorkerResult{Status: StatusCancelled, Error: fmt.Sprintf("cancelled: %v", err)}
	case errors.As(err, &protocolErr):
		return WorkerResult{Status: StatusError, Error: protocolErr.Error()}
	case errors.As(err, &readinessErr):
		return WorkerResult{Status: StatusUnavailable, Error: readinessErr.Error()}
	case errors.As(err, &modelErr):
		return WorkerResult{Status: StatusUnavailable, Error: modelErr.Error()}
	case errors.As(err, &taskErr):
		return WorkerResult{Status: StatusFailed, Error: taskErr.Error()}
	default:
		return WorkerResult{Status: StatusError, Error: fmt.Sprintf("worker failure: %v", err)}
	}
}
