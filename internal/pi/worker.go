package pi

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Worker result statuses.
const (
	StatusCompleted   = "completed"
	StatusFailed      = "failed"
	StatusTimedOut    = "timed-out"
	StatusCancelled   = "cancelled"
	StatusUnavailable = "unavailable"
	StatusError       = "error"
)

// maxContinuationAttempts bounds how many further turns the worker takes on
// the same live client after a turn settled without a final answer. The bound
// is fixed: there is no flag, config key, or tunable for it.
const maxContinuationAttempts = 2

// continuationPrompt is the one fixed English sentence submitted as the
// continuation prompt after a turn ended without a final answer. It is never
// interpolated with anything, least of all the upstream errorMessage: the
// error text is reported verbatim in the worker error, which travels with the
// result into the JSON output and the stored run record; it never reaches the
// continuation prompt, the warnings, or the debug stream.
const continuationPrompt = "Your previous turn ended without a final answer. Continue the task from where you stopped without redoing completed work; if it was already complete, restate the final result."

// wrapUpPrompt is the one fixed English sentence submitted as the single final
// turn when the worker's working deadline ends a run while the parent context
// is still alive. It asks for a short report and forbids further tools, so the
// model's streamed reply lands in partialExplanation. Like continuationPrompt
// it is never interpolated with anything.
const wrapUpPrompt = "Your time is almost up. Stop working and do not call any more tools. In a few sentences, report what you did, what you measured, and what is still unfinished."

// timeoutReserveFraction and maxTimeoutReserve bound the time the worker keeps
// back from a caller's deadline for one final wrap-up report. When the working
// context carries a deadline, the working turns run under a derived context
// that ends reserve before it, where
//
//	reserve = min(remaining/timeoutReserveFraction, maxTimeoutReserve)
//
// and remaining is measured once, right before the first prompt of the task. A
// context without a deadline derives no working context and keeps no reserve:
// there is no flag or config key; tests override timeoutReserveFraction to get
// a reserve that is large compared to scheduler jitter.
var timeoutReserveFraction = 10

const maxTimeoutReserve = 2 * time.Minute

// ProcessObserver is told the identity of the process one worker
// started, at the moment it starts: the worker id it ran under and the
// launched process's pid. It is the run-level passenger that carries
// the identity out of the worker while the run is in flight — the
// identity exists only then, so it can never be recovered later.
type ProcessObserver func(workerID int, pid int)

// Activity is one point-in-time report of what a worker's Pi subprocess
// is doing: the moment the last Pi event was observed, how many tool
// calls have started so far, and the last/current tool name. Names pass
// through the fixed allowlist projection, so the field carries either a
// built-in name or the fixed unknown placeholder — never raw Pi text,
// arguments, or output.
type Activity struct {
	LastEventAt time.Time `json:"lastEventAt"`
	LastTool    string    `json:"lastTool,omitempty"`
	ToolCalls   int       `json:"toolCalls"`
}

// ActivityObserver is told one worker's activity while its run is in
// flight: the worker id it ran under and the activity observed. It is
// best effort — the observer's failure never fails a run.
type ActivityObserver func(workerID int, activity Activity)

// WorkerRequest describes one foreground worker invocation.
type WorkerRequest struct {
	Model         string
	ThinkingLevel ThinkingLevel
	Prompt        string
	Workspace     string
	// WorkerID is operational metadata used only to label debug lines;
	// the zero value (direct callers) defaults to worker 1, and the
	// controller passes 1..N. It never appears in results or JSON.
	WorkerID int
	// Debug is the lifecycle sink; nil disables all debug logging.
	Debug *DebugSink
	// TranscriptDir, when set, is an existing private directory the caller
	// owns: Pi keeps its session there instead of in a temporary directory,
	// and the worker never removes it.
	TranscriptDir string
	// OnProcessStart, when non-nil, is called once per worker with the
	// identity of the process it launched, immediately after the process
	// starts. It is separate from Debug: the record must be written on
	// every run, while debug output is off unless requested.
	OnProcessStart ProcessObserver
	// OnActivity, when non-nil, is called while the model turn is in
	// flight: on every tool start, and otherwise at most once per activity
	// interval. It is best effort — activity must never fail a run.
	OnActivity ActivityObserver
	// Controls, when non-nil, is a serial channel of typed worker controls
	// serviced while the model turn is in flight, between Prompt and the
	// terminal agent_settled event. The owning run drains exactly one
	// in-flight control at a time: a steer or abort request is written,
	// its correlated response is consumed, then the next control is read.
	// nil preserves the exact WaitSettled behavior. The worker reads
	// exactly one control at a time and never pipelines them.
	Controls <-chan WorkerControl
}

// WorkerControlKind names one typed control the worker can service during
// the in-flight wait. The values are exact wire commands: WorkerControlSteer
// carries a steering message and WorkerControlAbort carries no payload.
type WorkerControlKind string

const (
	WorkerControlSteer WorkerControlKind = "steer"
	WorkerControlAbort WorkerControlKind = "abort"
)

// WorkerControl is one typed control request serviced by the worker while
// the model turn is in flight. The Kind selects the wire command, Message
// is the steer payload (ignored for abort), and Result receives one
// deterministic error outcome for this control only — nil on success or
// a typed *TaskError on a correlated rejection, or one of context /
// transport / protocol errors when the wait ends. A valid Result channel
// is non-nil, buffered, and empty when submitted; the worker owns the
// single send and delivers the outcome via a blocking send.
type WorkerControl struct {
	Kind    WorkerControlKind
	Message string
	Result  chan<- error
}

// DataFile reports one file carried into a worker's prompt as material:
// the path, composed into the prompt as the section label, the byte
// count of how much content was carried, and the SHA-256 of the content
// as read, which identifies which content was carried. It is never
// produced by the worker — the worker receives only the composed prompt
// and has no knowledge of data files — so the run layer records it in
// the result from what it composed. Content itself is never reported.
type DataFile struct {
	Path   string `json:"path"`
	Bytes  int    `json:"byteCount"`
	SHA256 string `json:"sha256"`
}

// WorkerResult is the concise result of one worker invocation.
type WorkerResult struct {
	Model                  string        `json:"model"`
	RequestedThinkingLevel ThinkingLevel `json:"requestedThinkingLevel,omitempty"`
	ThinkingLevel          ThinkingLevel `json:"thinkingLevel,omitempty"`
	ThinkingFallback       bool          `json:"thinkingFallback,omitempty"`
	Warning                string        `json:"warning,omitempty"`
	Explanation            string        `json:"explanation,omitempty"`
	// PartialExplanation is the assistant text observed before the run ended
	// without a final text: the retained recent text_delta content captured
	// while it streamed. It is at most MaxFrameBytes UTF-8 bytes; when the
	// stream exceeds that shared aggregate budget, older text is evicted on a
	// UTF-8 boundary. It is present only when explanation is absent — a run
	// that ended mid-message still reports what it produced, while a completed
	// run never carries it — so a consumer reading explanation can always
	// assume the model finished.
	PartialExplanation string `json:"partialExplanation,omitempty"`
	Status             string `json:"status"`
	Error              string `json:"error,omitempty"`
	// ContinuationAttempts is the number of continuation prompts the worker
	// sent after a turn settled without a final answer. It is zero on a run
	// whose first turn produced a final answer, and never more than
	// maxContinuationAttempts. When non-zero it is present in the JSON result
	// and the worker warning names the count and whether the retries produced
	// the final answer.
	ContinuationAttempts int `json:"continuationAttempts,omitempty"`
	// DataFiles lists each file carried into the prompt as material,
	// populated by the run layer from what it composed; absent when the
	// task carried no material.
	DataFiles []DataFile `json:"data,omitempty"`
	// AcceptedAt, StartedAt, FinishedAt, and ExecutionTimeout are the run
	// layer's own timeline record, stamped by the controller from what it
	// accepted and executed; the worker process never sets them. AcceptedAt
	// and ExecutionTimeout are present only when admission is configured,
	// and StartedAt is absent for a worker that never began execution.
	AcceptedAt       *time.Time `json:"acceptedAt,omitempty"`
	StartedAt        *time.Time `json:"startedAt,omitempty"`
	FinishedAt       *time.Time `json:"finishedAt,omitempty"`
	ExecutionTimeout string     `json:"executionTimeout,omitempty"`
	// Usage is the summed usage of the worker's assistant messages as Pi
	// reported it: token counts and US-dollar cost figures pass through
	// unchanged, and pi-worker derives no price of its own. It is nil
	// when no message reported a non-zero usage figure — never measured,
	// or only zeros reported — so a provider that reports no numbers
	// leaves the field absent rather than claiming a free run.
	Usage *Usage `json:"usage,omitempty"`
	// CacheWarmUsage is Pi's own figures for the cache-warm requests Pi
	// sent on its own during this worker, passed through unchanged. Those
	// requests are not included in Usage: the full spend is the two
	// added together. It is nil when Pi reported no warm request with a
	// non-zero figure.
	CacheWarmUsage *Usage `json:"cacheWarmUsage,omitempty"`
	// Transcript is the absolute path of the session file Pi wrote into the
	// request's TranscriptDir. It is absent when the request kept no
	// transcript, Pi reported no session file, the file is not directly in
	// that directory, or Pi never wrote it.
	Transcript string `json:"transcript,omitempty"`
}

// Worker runs one foreground worker through Pi JSONL RPC.
type Worker interface {
	Run(context.Context, WorkerRequest) WorkerResult
}

// DefaultWorker launches the host pi executable and drives the documented
// worker lifecycle.
type DefaultWorker struct {
	executable string
}

// New returns a Worker that launches the given host pi executable.
func New(executable string) Worker {
	return &DefaultWorker{executable: executable}
}

// Run validates the request, starts pi in the workspace, verifies the exact
// provider/model against get_available_models, activates it with set_model,
// submits the prompt, waits for agent_settled, and returns the final
// assistant text. It never silently falls back to another model.
func (w *DefaultWorker) Run(ctx context.Context, req WorkerRequest) (result WorkerResult) {
	if req.Model == "" {
		return WorkerResult{Status: StatusFailed, Error: "model is required"}
	}
	thinking := thinkingOutcome{requested: req.ThinkingLevel}
	// Usage is measured on every path after the model guard: every
	// return funnels through withThinking, so a failed or timed-out run
	// still reports what it spent. Only the model-required return above
	// is outside that rule. Validation failures before the client is
	// created snapshot nil: no frame was observed, so usage is absent
	// rather than zero.
	usage := &usageAccumulator{}
	// cacheWarm measures the cache-warm requests Pi sends on its own to
	// keep the provider's prompt cache alive while a tool runs. They are
	// kept apart from usage so the assistant messages' total stays the
	// assistant messages' total, and the caller can add the two figures
	// for the full spend. It obeys the same rule as usage: every return
	// after the model guard funnels through withThinking.
	cacheWarm := &cacheWarmAccumulator{}
	// transcript holds the last assistant message's text as it streams,
	// the partial counterpart of explanation: withThinking reports it when
	// the run ends without a final text, so a failed or timed-out run
	// still carries the text it produced. It obeys the same rule as usage:
	// every return after the model guard funnels through withThinking.
	// Validation failures before the client is created snapshot empty: no
	// frame was observed.
	transcript := &transcriptAccumulator{}
	// activity is the worker's liveness report. It is created once per Run,
	// outside the startup-retry loop, so a retried startup shares one
	// observer and one activity timeline. It is best effort and never
	// fails the run.
	activity := &activityAccumulator{workerID: req.WorkerID, observe: req.OnActivity, now: time.Now}
	// sessionFile is the session file Pi reported on the successful startup
	// attempt; withThinking reports it as the transcript on every return.
	var sessionFile string
	withThinking := func(result WorkerResult) WorkerResult {
		result.Transcript = keptTranscript(req.TranscriptDir, sessionFile)
		result.Usage = usage.snapshot()
		result.CacheWarmUsage = cacheWarm.snapshot()
		if result.Explanation == "" {
			result.PartialExplanation = transcript.snapshot()
		}
		return thinking.apply(result)
	}
	if req.ThinkingLevel != "" {
		if parsed, ok := ParseThinkingLevel(string(req.ThinkingLevel)); !ok || parsed != req.ThinkingLevel {
			return withThinking(WorkerResult{Model: req.Model, Status: StatusFailed, Error: fmt.Sprintf("invalid thinking level %q", req.ThinkingLevel)})
		}
	}
	if req.Prompt == "" {
		return withThinking(WorkerResult{Model: req.Model, Status: StatusFailed, Error: "prompt is required"})
	}
	if req.Workspace == "" {
		return withThinking(WorkerResult{Model: req.Model, Status: StatusFailed, Error: "workspace is required"})
	}
	provider, id, ok := splitModelSelector(req.Model)
	if !ok {
		return withThinking(WorkerResult{Model: req.Model, Status: StatusFailed, Error: fmt.Sprintf("invalid model selector %q: expected provider/model", req.Model)})
	}
	if err := ctx.Err(); err != nil {
		// An already-expired deadline must surface as timed-out (exit 7
		// path) and an already-cancelled context as cancellation (exit 8
		// path); either way the host executable must not launch.
		if errors.Is(err, context.DeadlineExceeded) {
			return withThinking(WorkerResult{Model: req.Model, Status: StatusTimedOut, Error: fmt.Sprintf("timed out: %v", err)})
		}
		return withThinking(WorkerResult{Model: req.Model, Status: StatusCancelled, Error: fmt.Sprintf("cancelled: %v", err)})
	}
	debug := req.Debug.Worker(workerID(req.WorkerID))
	stopHeartbeat := func() {}
	defer func() {
		stopHeartbeat()
		debug.LogTerminal("status="+result.Status, "total="+debug.Elapsed().Round(time.Millisecond).String())
	}()
	requestedDebug := "default"
	if req.ThinkingLevel != "" {
		requestedDebug = string(req.ThinkingLevel)
	}

	var (
		successProc               *Process
		client                    *Client
		successThinking           thinkingOutcome
		startupWarning            string
		lastRetryableFailureClass string
	)
	for attempt := 1; attempt <= 3; attempt++ {
		debug.Log(debugStarting, "provider="+provider, "model="+id, "thinking-requested="+requestedDebug)
		attemptThinking := thinkingOutcome{requested: req.ThinkingLevel}

		var proc *Process
		var err error
		if req.TranscriptDir != "" {
			proc = NewTranscriptProcess(w.executable, req.Workspace, req.TranscriptDir)
		} else {
			proc, err = NewProcess(w.executable, req.Workspace)
		}
		if err != nil {
			if attempt < 3 {
				lastRetryableFailureClass = StatusUnavailable
				continue
			}
			thinking = attemptThinking
			return withThinking(WorkerResult{Model: req.Model, Status: StatusUnavailable, Error: err.Error()})
		}

		if err := proc.Start(ctx); err != nil {
			_ = proc.Close()
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				thinking = attemptThinking
				return withThinking(w.classify(req.Model, ctx, err))
			}
			if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
				thinking = attemptThinking
				return withThinking(w.classify(req.Model, ctx, err))
			}
			failure := WorkerResult{Model: req.Model, Status: StatusUnavailable, Error: fmt.Sprintf("start pi: %v", err)}
			if attempt < 3 {
				lastRetryableFailureClass = failure.Status
				continue
			}
			thinking = attemptThinking
			return withThinking(failure)
		}

		attemptStop := debug.startHeartbeat(proc.Running)
		stopHeartbeat = attemptStop
		if req.OnProcessStart != nil {
			// The observer receives the raw WorkerID, never the debug-label
			// normalization on the line above: the record must pair the pid
			// with the identity the caller assigned, not the label a direct
			// caller's zero value would map to worker 1. The pid guard
			// mirrors Pid's condition: no identity exists before the child
			// starts, and Pid never reports one after it is reaped.
			if pid := proc.Pid(); pid != 0 {
				req.OnProcessStart(req.WorkerID, pid)
			}
		}

		client = NewClient(proc.Stdin(), proc.Stdout(), eventHandlers{usage, transcript, cacheWarm, activity}, debug)
		attemptThinking, attemptSessionFile, failure, retryable, ok := w.prePromptAttempt(ctx, req, provider, id, client)
		if ok {
			successProc = proc
			successThinking = attemptThinking
			sessionFile = attemptSessionFile
			if attempt > 1 {
				startupWarning = startupRetryWarning(attempt, lastRetryableFailureClass)
			}
			break
		}

		thinking = attemptThinking
		attemptStop()
		closeProcessThenClient(proc, client)
		if retryable && attempt < 3 {
			lastRetryableFailureClass = failure.Status
			continue
		}
		return withThinking(failure)
	}
	if successProc == nil {
		return withThinking(WorkerResult{Model: req.Model, Status: StatusUnavailable, Error: "startup attempts exhausted"})
	}
	// The successful run's single teardown: deferring the helper keeps the
	// Process close ahead of the Client close despite LIFO defer order.
	defer closeProcessThenClient(successProc, client)

	thinking = successThinking
	if startupWarning != "" {
		if thinking.warning != "" {
			thinking.warning = startupWarning + "; " + thinking.warning
		} else {
			thinking.warning = startupWarning
		}
	}
	debugFields := []string{"thinking-effective=" + string(thinking.effective)}
	if thinking.fallback {
		debugFields = append(debugFields, "thinking-fallback=true")
	}
	debug.Log(debugThinking, debugFields...)

	continuationAttempts := 0
	// finalize projects the continuation record onto every return after the
	// startup handshake: the count of continuation prompts sent, and the one
	// warning a run that retried carries. Usage and partial text are already
	// projected by withThinking on every attempt, so a retried run's reported
	// spend includes the failed turns.
	finalize := func(result WorkerResult) WorkerResult {
		result.ContinuationAttempts = continuationAttempts
		if continuationAttempts > 0 {
			warning := continuationFailedWarning(continuationAttempts)
			if result.Status == StatusCompleted {
				warning = continuationSucceededWarning(continuationAttempts)
			}
			if thinking.warning != "" {
				thinking.warning = thinking.warning + "; " + warning
			} else {
				thinking.warning = warning
			}
		}
		return withThinking(result)
	}

	// The submit-and-wait sequence below is the single owned FrameReader
	// consumer window, reused unchanged for the original prompt and for every
	// continuation prompt. A turn that settles without a final answer — an
	// assistant error stop or an empty final text — is continued on the same
	// live client, whose session and host process stay alive until Run
	// returns, for at most maxContinuationAttempts further turns. The
	// errorMessage beside an error stop is reported verbatim in the worker
	// error when the run fails, which travels with the result into the JSON
	// output and the stored run record; it never reaches the continuation
	// prompt, the warnings, or the debug stream.
	//
	// When the caller's context carries a deadline, every working turn runs
	// under a derived working context that ends reserve before the caller's
	// deadline. When that working deadline is what ends a wait and the parent
	// context is still alive, the worker stops the turn, sends exactly one
	// fixed wrap-up prompt, and returns timed-out; the wrap-up turn's streamed
	// text becomes partialExplanation. That final turn is never a continuation:
	// it is not counted in continuationAttempts and never followed by another
	// prompt. A parent cancellation or parent deadline never triggers it.
	workCtx := ctx
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		reserve := remaining / time.Duration(timeoutReserveFraction)
		if reserve > maxTimeoutReserve {
			reserve = maxTimeoutReserve
		}
		if reserve < 0 {
			reserve = 0
		}
		var workCancel context.CancelFunc
		workCtx, workCancel = context.WithDeadline(ctx, deadline.Add(-reserve))
		defer workCancel()
	}
	// waitSettled is the single settlement-wait path, reused for every working
	// turn and for the wrap-up turn: controlled when the caller supervises the
	// turn, plain otherwise.
	waitSettled := func(waitCtx context.Context) error {
		if req.Controls == nil {
			return client.WaitSettled(waitCtx)
		}
		return client.WaitSettledControlled(waitCtx, req.Controls)
	}
	// workDeadlineReached reports whether the working context's own deadline
	// ended the current wait while the parent context is still alive. That is
	// the one condition for a wrap-up turn: a parent cancellation or the
	// parent's own deadline is classified unchanged.
	workDeadlineReached := func() bool {
		return errors.Is(workCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil
	}
	// wrapUp stops the interrupted turn and spends the reserve on one final
	// report. Whatever the abort, the waits, or the wrap-up prompt do, the run
	// still ends timed-out: classify against the working context supplies the
	// same error text as an ordinary timeout, and finalize fills
	// partialExplanation from the text the wrap-up turn streamed. Abort and the
	// waits use the parent context, which is still alive by construction. It
	// also measures how long stopping the turn took and how long the report
	// itself took, and appends exactly one warning line naming how the wrap-up
	// ended — completed, cut off at the time limit, no report text, or the
	// prompt could not be sent. The report turn runs at the lowest thinking
	// level the model offers when that is lower than the working level, best
	// effort.
	wrapUp := func() WorkerResult {
		stopStarted := time.Now()
		_ = client.Abort(ctx)
		_ = waitSettled(ctx)
		stop := time.Since(stopStarted)
		// earlierTextPresent is measured between stopping the interrupted turn
		// and sending the wrap-up prompt: at that moment snapshot() holds only
		// text the run produced before the wrap-up, so it answers whether the
		// report started from earlier text.
		earlierTextPresent := transcript.snapshot() != ""

		// The report only summarizes text already in context, so it does not
		// need deep reasoning: best effort, run it at the lowest level the
		// model offers when that is lower than the working level. Any failure
		// keeps the working level.
		reportThinking := thinking.effective
		if levels, err := client.GetAvailableThinkingLevels(ctx); err == nil {
			if lowest, ok := lowestThinkingLevel(levels); ok && lowest != thinking.effective {
				if err := client.SetThinkingLevel(ctx, lowest); err == nil {
					reportThinking = lowest
				}
			}
		}

		deltasBefore := transcript.textDeltaCount()
		reportStarted := time.Now()
		promptErr := client.Prompt(ctx, wrapUpPrompt)
		var waitErr error
		// A rejected prompt arms no settlement wait, so waiting here would block
		// until the parent deadline for nothing: the reserve is spent returning
		// instead.
		if promptErr == nil {
			waitErr = waitSettled(ctx)
		}
		report := time.Since(reportStarted)
		streamedText := transcript.textDeltaCount() > deltasBefore

		var wrapUpWarning string
		switch {
		case promptErr != nil:
			wrapUpWarning = wrapUpPromptFailedWarning(stop, earlierTextPresent, reportThinking)
		case waitErr == nil && streamedText:
			wrapUpWarning = wrapUpReportCompletedWarning(stop, report, earlierTextPresent, reportThinking)
		case waitErr != nil && streamedText:
			wrapUpWarning = wrapUpReportCutOffWarning(stop, report, earlierTextPresent, reportThinking)
		default:
			wrapUpWarning = wrapUpNoReportTextWarning(stop, report, earlierTextPresent, reportThinking)
		}
		if thinking.warning != "" {
			thinking.warning = thinking.warning + "; " + wrapUpWarning
		} else {
			thinking.warning = wrapUpWarning
		}
		return finalize(w.classify(req.Model, workCtx, workCtx.Err()))
	}
	prompt := req.Prompt
	assistantMessagesAtContinuation := transcript.assistantMessageCount()
	for {
		// Submit on the parent context so a mid-round-trip deadline keeps the gate armed for the wrap-up branch; classify its failure against that same context.
		if err := client.Prompt(ctx, prompt); err != nil {
			return finalize(w.classify(req.Model, ctx, err))
		}
		// The wait between Prompt and the terminal agent_settled event is the
		// single owned FrameReader consumer window: when Controls is nil the
		// existing WaitSettled path runs unchanged; when Controls is non-nil
		// WaitSettledControlled selects between pumped frames and one typed
		// control at a time, keeping the same sole-consumer invariant during
		// the model turn.
		if err := waitSettled(workCtx); err != nil {
			if workDeadlineReached() {
				return wrapUp()
			}
			return finalize(w.classify(req.Model, workCtx, err))
		}
		// Read on the parent context so an answer that settled before the working deadline is kept; classify its failure against that same context.
		text, err := client.GetLastAssistantText(ctx)
		if err != nil {
			return finalize(w.classify(req.Model, ctx, err))
		}
		// Pi 1.6.0+ may return an older reply when the newest one is textless and unfinished (issue #565).
		if !transcript.assistantError() && !transcript.latestAssistantWithoutText() && strings.TrimSpace(text) != "" {
			return finalize(WorkerResult{Model: req.Model, Status: StatusCompleted, Explanation: text})
		}
		// A turn that settles without a final answer is a continuable stop
		// whether the stable assistant error stop carries it or the final text
		// is empty: the turn is over, the work may be unfinished, and the
		// session is intact and re-promptable. Both stops go through the gates
		// below unchanged, and the failure text names the stop that ended the
		// run.
		//
		// stopReason is Pi's stable classification of the assistant message.
		// Its accompanying errorMessage is Pi's own failure text and is
		// appended to the worker error verbatim: no classification, no
		// dictionary, no rewriting. An error stop is not a completed answer
		// even if the turn emitted some text; withThinking preserves any such
		// streamed text as partialExplanation.
		stopError := "agent settled without producing final text"
		if transcript.assistantError() {
			stopError = "upstream/model turn ended with an error"
			if errorText := transcript.assistantErrorMessage(); errorText != "" {
				stopError += ": " + errorText
			}
		}
		if err := workCtx.Err(); err != nil {
			// The working context is the one that ends the run's turns: its
			// deadline spends the reserve on the wrap-up report, while a parent
			// cancellation or parent deadline is classified unchanged. A
			// cancelled run is never re-prompted, and a wrap-up turn is never a
			// continuation.
			if workDeadlineReached() {
				return wrapUp()
			}
			return finalize(w.classify(req.Model, workCtx, err))
		}
		if continuationAttempts >= maxContinuationAttempts {
			return finalize(WorkerResult{Model: req.Model, Status: StatusFailed, Error: stopError})
		}
		if continuationAttempts > 0 && transcript.assistantMessageCount() == assistantMessagesAtContinuation {
			// The retried turn settled without starting a newer assistant
			// message, so nothing about the conversation changed: the same stop
			// repeats deterministically. One attempt is the whole evidence
			// needed, so the second is not spent.
			return finalize(WorkerResult{Model: req.Model, Status: StatusFailed, Error: stopError})
		}
		continuationAttempts++
		assistantMessagesAtContinuation = transcript.assistantMessageCount()
		prompt = continuationPrompt
		debug.Log(debugContinuation, fmt.Sprintf("attempt=%d", continuationAttempts))
	}
}

// prePromptAttempt drives the entire startup handshake before the prompt is
// submitted. It returns a filled thinking projection and the session file Pi
// reported on success, and a typed failure plus retryability on transient
// pre-prompt problems.
func (w *DefaultWorker) prePromptAttempt(ctx context.Context, req WorkerRequest, provider, id string, client *Client) (thinking thinkingOutcome, sessionFile string, failure WorkerResult, retryable, ok bool) {
	thinking = thinkingOutcome{requested: req.ThinkingLevel}

	models, err := client.GetAvailableModels(ctx)
	if err != nil {
		return thinking, "", w.classify(req.Model, ctx, err), retryableStartupFailure(err), false
	}
	found := false
	for _, model := range models {
		if model.Provider == provider && model.ID == id {
			found = true
			break
		}
	}
	if !found {
		return thinking, "", WorkerResult{Model: req.Model, Status: StatusUnavailable, Error: fmt.Sprintf("model %q is not in the available catalog; no fallback attempted", req.Model)}, false, false
	}
	if err := client.SetModel(ctx, provider, id); err != nil {
		return thinking, "", w.classify(req.Model, ctx, err), retryableStartupFailure(err), false
	}
	baseline, err := client.GetState(ctx)
	if err != nil {
		return thinking, "", w.classify(req.Model, ctx, err), retryableStartupFailure(err), false
	}
	if err := validateStateModel(baseline, provider, id); err != nil {
		return thinking, "", w.classify(req.Model, ctx, err), false, false
	}
	thinking.effective = baseline.ThinkingLevel

	if req.ThinkingLevel != "" {
		levels, err := client.GetAvailableThinkingLevels(ctx)
		if err != nil {
			return thinking, "", w.classify(req.Model, ctx, err), retryableStartupFailure(err), false
		}
		requestedListed := thinkingLevelsContain(levels, req.ThinkingLevel)
		target := req.ThinkingLevel
		apply := requestedListed
		if !requestedListed {
			thinking.fallback = true
			if nearest, ok := nearestThinkingLevel(levels, req.ThinkingLevel); ok && nearest != baseline.ThinkingLevel {
				target = nearest
				apply = true
			} else {
				thinking.warning = thinkingFallbackWarning(req.ThinkingLevel, baseline.ThinkingLevel, "unavailable")
			}
		}
		if apply {
			err := client.SetThinkingLevel(ctx, target)
			var rejected *ThinkingLevelRejectedError
			switch {
			case err == nil:
				confirmed, stateErr := client.GetState(ctx)
				if stateErr != nil {
					return thinking, "", w.classify(req.Model, ctx, stateErr), retryableStartupFailure(stateErr), false
				}
				if stateErr := validateStateModel(confirmed, provider, id); stateErr != nil {
					return thinking, "", w.classify(req.Model, ctx, stateErr), false, false
				}
				if confirmed.ThinkingLevel != target {
					return thinking, "", w.classify(req.Model, ctx, newProtocolError("get_state did not confirm requested thinking level")), false, false
				}
				thinking.effective = confirmed.ThinkingLevel
				if !requestedListed {
					thinking.warning = thinkingNearestWarning(req.ThinkingLevel, target)
				}
			case errors.As(err, &rejected):
				confirmed, stateErr := client.GetState(ctx)
				if stateErr != nil {
					return thinking, "", w.classify(req.Model, ctx, stateErr), retryableStartupFailure(stateErr), false
				}
				if stateErr := validateStateModel(confirmed, provider, id); stateErr != nil {
					return thinking, "", w.classify(req.Model, ctx, stateErr), false, false
				}
				if confirmed.ThinkingLevel != baseline.ThinkingLevel {
					return thinking, "", w.classify(req.Model, ctx, newProtocolError("rejected thinking change did not preserve Pi default")), false, false
				}
				thinking.fallback = true
				if requestedListed {
					thinking.warning = thinkingFallbackWarning(req.ThinkingLevel, baseline.ThinkingLevel, "rejected")
				} else {
					thinking.warning = thinkingFallbackWarning(req.ThinkingLevel, baseline.ThinkingLevel, "unavailable")
				}
			default:
				return thinking, "", w.classify(req.Model, ctx, err), retryableStartupFailure(err), false
			}
		}
	}
	return thinking, baseline.SessionFile, WorkerResult{}, false, true
}

// keptTranscript returns the session file Pi reported when it lies directly
// in the transcript directory and exists there as a regular file, and ""
// otherwise: a path Pi reports anywhere else is never echoed. Pi creates the
// file lazily, with the first message, so a worker that ended before its
// prompt has none.
func keptTranscript(dir, sessionFile string) string {
	if dir == "" || sessionFile == "" || filepath.Clean(sessionFile) != sessionFile || filepath.Dir(sessionFile) != dir {
		return ""
	}
	if info, err := os.Lstat(sessionFile); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return sessionFile
}

// closeProcessThenClient is the single teardown for a started host process
// and its RPC client. The Process must be closed BEFORE the Client: closing
// the client first closes the child's stdout pipe, and a root that then
// writes and exits on the broken pipe is reaped before Process.Close can
// snapshot its lineage, so descendants alive at that moment escape cleanup.
// Stdout must remain open until containment has snapshotted and reaped the
// tree, which only a process-first close guarantees. Cleanup errors are
// ignored here, as at every call site.
func closeProcessThenClient(proc *Process, client *Client) {
	if proc != nil {
		_ = proc.Close()
	}
	if client != nil {
		_ = client.Close()
	}
}

func startupRetryWarning(attempt int, priorFailureClass string) string {
	if attempt <= 1 || priorFailureClass == "" {
		return ""
	}
	return fmt.Sprintf("startup succeeded on attempt %d/3 after %s startup failure", attempt, priorFailureClass)
}

// continuationSucceededWarning is the one warning a run that retried after a
// turn ended without a final answer carries when a continuation turn produced
// the final answer.
func continuationSucceededWarning(attempt int) string {
	return fmt.Sprintf("continuation succeeded on attempt %d/%d after a turn that ended without a final answer", attempt, maxContinuationAttempts)
}

// continuationFailedWarning is the one warning a run that retried after a
// turn ended without a final answer carries when it ended without a completed
// continuation. It names the attempts made; the result's error text stays the
// fixed wording for the stop that ended the run.
func continuationFailedWarning(attempt int) string {
	return fmt.Sprintf("continuation attempt %d/%d after a turn that ended without a final answer; the run still ended without a final answer", attempt, maxContinuationAttempts)
}

// wrapUpPromptFailedWarning is the one wrap-up warning when Pi did not accept
// the wrap-up prompt, so no report turn ever started. It still names how long
// stopping the interrupted turn took, whether earlier assistant text was
// retained before the wrap-up prompt, and the level set for the report turn, which never started.
func wrapUpPromptFailedWarning(stop time.Duration, earlierTextPresent bool, reportThinking ThinkingLevel) string {
	return fmt.Sprintf("timeout wrap-up: stopping took %s; report prompt could not be sent%s%s", stop.Round(time.Millisecond), earlierTextClause(earlierTextPresent), reportThinkingClause(reportThinking))
}

// wrapUpReportCompletedWarning is the one wrap-up warning when the wrap-up
// turn settled carrying report text. It names how long stopping the
// interrupted turn took, how long the report took, whether earlier assistant
// text was retained before the wrap-up prompt, and the level the report turn
// ran at.
func wrapUpReportCompletedWarning(stop, report time.Duration, earlierTextPresent bool, reportThinking ThinkingLevel) string {
	return fmt.Sprintf("timeout wrap-up: stopping took %s; report completed after %s%s%s", stop.Round(time.Millisecond), report.Round(time.Millisecond), earlierTextClause(earlierTextPresent), reportThinkingClause(reportThinking))
}

// wrapUpReportCutOffWarning is the one wrap-up warning when the wrap-up turn
// streamed report text but the time limit ended it before it settled. It also
// names whether earlier assistant text was retained before the wrap-up prompt
// and the level the report turn ran at.
func wrapUpReportCutOffWarning(stop, report time.Duration, earlierTextPresent bool, reportThinking ThinkingLevel) string {
	return fmt.Sprintf("timeout wrap-up: stopping took %s; report cut off at the time limit after %s%s%s", stop.Round(time.Millisecond), report.Round(time.Millisecond), earlierTextClause(earlierTextPresent), reportThinkingClause(reportThinking))
}

// wrapUpNoReportTextWarning is the one wrap-up warning when the wrap-up turn
// contributed no report text, whether it settled silently or never settled. It
// names how long stopping the interrupted turn took, how long waiting for the
// report took, whether earlier assistant text was retained before the wrap-up
// prompt, and the level the report turn ran at.
func wrapUpNoReportTextWarning(stop, report time.Duration, earlierTextPresent bool, reportThinking ThinkingLevel) string {
	return fmt.Sprintf("timeout wrap-up: stopping took %s; no report text after %s%s%s", stop.Round(time.Millisecond), report.Round(time.Millisecond), earlierTextClause(earlierTextPresent), reportThinkingClause(reportThinking))
}

// earlierTextClause renders the trailing clause every wrap-up warning carries:
// whether the run had retained assistant text immediately before the wrap-up
// prompt was sent.
func earlierTextClause(earlierTextPresent bool) string {
	if earlierTextPresent {
		return "; earlier text: present"
	}
	return "; earlier text: none"
}

// reportThinkingClause renders the trailing clause every wrap-up warning
// carries: the thinking level the wrap-up report turn ran at.
func reportThinkingClause(reportThinking ThinkingLevel) string {
	return fmt.Sprintf("; report thinking: %s", reportThinking)
}

func retryableStartupFailure(err error) bool {
	var protocolErr *ProtocolError
	var readinessErr *ReadinessError
	var transportErr *transportError
	return errors.As(err, &transportErr) || errors.As(err, &readinessErr) || errors.As(err, &protocolErr)
}

// workerID maps an unset or invalid worker identity onto worker 1: direct
// callers leave WorkerID zero and the controller passes 1..N.
func workerID(id int) int {
	if id <= 0 {
		return 1
	}
	return id
}

// splitModelSelector parses an exact provider/model selector: the part
// before the first slash is the provider and the remainder is the id. It
// asks the one selector rule whether the halves name something — that rule
// and this parser must never disagree. The catalog-membership check that
// follows is what decides whether the name is usable.
func splitModelSelector(selector string) (provider, id string, ok bool) {
	provider, id, found := strings.Cut(selector, "/")
	if !found {
		return "", "", false
	}
	if _, ruleOK := ExactModelSelector(provider, id); !ruleOK {
		return "", "", false
	}
	return provider, id, true
}

// classify maps an RPC failure onto a worker status, honoring context
// cancellation and timeout before protocol classification.
func (w *DefaultWorker) classify(model string, ctx context.Context, err error) WorkerResult {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return WorkerResult{Model: model, Status: StatusTimedOut, Error: fmt.Sprintf("timed out: %v", err)}
	case errors.Is(ctx.Err(), context.Canceled):
		return WorkerResult{Model: model, Status: StatusCancelled, Error: fmt.Sprintf("cancelled: %v", err)}
	}
	var protocolErr *ProtocolError
	var readinessErr *ReadinessError
	var modelErr *ModelUnavailableError
	var taskErr *TaskError
	switch {
	case errors.As(err, &protocolErr):
		return WorkerResult{Model: model, Status: StatusError, Error: protocolErr.Error()}
	case errors.As(err, &readinessErr):
		return WorkerResult{Model: model, Status: StatusUnavailable, Error: readinessErr.Error()}
	case errors.As(err, &modelErr):
		return WorkerResult{Model: model, Status: StatusUnavailable, Error: modelErr.Error()}
	case errors.As(err, &taskErr):
		return WorkerResult{Model: model, Status: StatusFailed, Error: taskErr.Error()}
	default:
		return WorkerResult{Model: model, Status: StatusError, Error: fmt.Sprintf("worker failure: %v", err)}
	}
}
