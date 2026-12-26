package pi

import (
	"context"
	"fmt"
	"time"
)

// wrapUpPrompt is fixed text, like continuationPrompt.
const wrapUpPrompt = "Your time is almost up. Stop working and do not call any more tools. In a few sentences, report what you did, what you measured, and what is still unfinished."

// The reserve kept back from a deadline is the time left divided by the
// reserve fraction, capped at maxTimeoutReserve.
const (
	defaultReserveFraction = 10
	maxTimeoutReserve      = 2 * time.Minute
)

// workingContext ends the working turns early enough to leave time for one
// wrap-up report before ctx's deadline. Without a deadline it returns ctx.
func (w *defaultWorker) workingContext(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return ctx, func() {}
	}
	fraction := w.reserveFraction
	if fraction == 0 {
		fraction = defaultReserveFraction
	}
	reserve := max(0, min(time.Until(deadline)/time.Duration(fraction), maxTimeoutReserve))
	return context.WithDeadline(ctx, deadline.Add(-reserve))
}

// wrapUp stops the interrupted turn and spends the reserve on one short report,
// which streams into partialExplanation. The run ends timed out whatever
// happens here, with one warning saying how the report went.
func (t *turnLoop) wrapUp(ctx, work context.Context) WorkerResult {
	started := time.Now()
	t.endCommands()
	_ = t.client.Abort(ctx)
	_ = t.client.WaitSettled(ctx)
	stopped := time.Since(started).Round(time.Millisecond)

	earlierText := "none"
	if t.report.transcript.snapshot() != "" {
		earlierText = "present"
	}
	level := t.lowerThinking(ctx)
	outcome := t.requestReport(ctx)
	t.report.wrapUpWarning = fmt.Sprintf("timeout wrap-up: stopping took %s; %s; earlier text: %s; report thinking: %s", stopped, outcome, earlierText, level)
	return classify(work, work.Err())
}

// lowerThinking moves to the lowest level the model offers, best effort, and
// returns the level the report will run at.
func (t *turnLoop) lowerThinking(ctx context.Context) ThinkingLevel {
	current := t.report.thinking.effective
	levels, err := t.client.GetAvailableThinkingLevels(ctx)
	if err != nil {
		return current
	}
	if lowest, ok := lowestThinkingLevel(levels); ok && lowest != current && t.client.SetThinkingLevel(ctx, lowest) == nil {
		return lowest
	}
	return current
}

// requestReport sends the wrap-up prompt and says how that turn ended.
func (t *turnLoop) requestReport(ctx context.Context) string {
	deltas := t.report.transcript.textDeltaCount()
	started := time.Now()
	// A rejected prompt arms no settlement wait. Waiting would only burn time.
	if err := t.client.Prompt(ctx, wrapUpPrompt); err != nil {
		return "report prompt could not be sent"
	}
	err := t.client.WaitSettled(ctx)
	took := time.Since(started).Round(time.Millisecond)
	switch {
	case t.report.transcript.textDeltaCount() == deltas:
		return fmt.Sprintf("no report text after %s", took)
	case err == nil:
		return fmt.Sprintf("report completed after %s", took)
	default:
		return fmt.Sprintf("report cut off at the time limit after %s", took)
	}
}
