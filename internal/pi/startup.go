package pi

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

// startupAttempts bounds how many fresh pi processes a run tries.
const startupAttempts = 3

// session is a pi process ready for a prompt, its RPC client, and the
// heartbeat watching it.
type session struct {
	proc          *piProcess
	client        *rpcClient
	stopHeartbeat func()
}

// close ends the process and the client. It leaves the heartbeat running.
func (s *session) close() {
	closeProcessThenClient(s.proc, s.client)
}

// closeProcessThenClient ends a started process and its client, in that order.
// Closing the client first closes the child's stdout pipe. A root that then
// writes, dies of the broken pipe and is reaped before piProcess.Close looks at
// it leaves its descendants running.
func closeProcessThenClient(proc *piProcess, client *rpcClient) {
	if proc != nil {
		_ = proc.Close()
	}
	if client != nil {
		_ = client.Close()
	}
}

// startFailure is one startup attempt that did not reach the first prompt.
type startFailure struct {
	result    WorkerResult
	retryable bool
}

// start gets pi ready for the first prompt, replacing the process after a
// transient failure.
func (w *defaultWorker) start(ctx context.Context, req WorkerRequest, model modelName, rep *report, debug *WorkerScope) (*session, *WorkerResult) {
	requested := "default"
	if req.ThinkingLevel != "" {
		requested = string(req.ThinkingLevel)
	}
	var lastClass Status
	for attempt := 1; ; attempt++ {
		debug.Log(debugStarting, "provider="+model.provider, "model="+model.id, "thinking-requested="+requested)
		started, failure := w.startOnce(ctx, req, model, rep, debug)
		if failure == nil {
			rep.startupWarning = startupRetryWarning(attempt, lastClass)
			return started, nil
		}
		if !failure.retryable || attempt == startupAttempts {
			return nil, &failure.result
		}
		lastClass = failure.result.Status
	}
}

// startOnce launches one process and takes it through the handshake.
func (w *defaultWorker) startOnce(ctx context.Context, req WorkerRequest, model modelName, rep *report, debug *WorkerScope) (*session, *startFailure) {
	rep.thinking = thinkingOutcome{requested: req.ThinkingLevel}
	proc, failure := w.launch(ctx, req)
	if failure != nil {
		return nil, failure
	}
	started := &session{proc: proc, stopHeartbeat: debug.startHeartbeat(proc.Running)}
	if req.OnProcessStart != nil {
		// The observer gets the caller's own worker id, not the debug label.
		if pid := proc.Pid(); pid != 0 {
			req.OnProcessStart(req.WorkerID, pid)
		}
	}
	started.client = newRPCClient(proc.Stdin(), proc.Stdout(), rep.events(), debug)
	rep.sessionFile, failure = handshake(ctx, started.client, model, &rep.thinking)
	if failure != nil {
		started.stopHeartbeat()
		started.close()
		return nil, failure
	}
	return started, nil
}

// launch starts a fresh pi process.
func (w *defaultWorker) launch(ctx context.Context, req WorkerRequest) (*piProcess, *startFailure) {
	unavailable := func(reason string) *startFailure {
		return &startFailure{result: WorkerResult{Status: StatusUnavailable, Error: reason}, retryable: true}
	}
	var proc *piProcess
	if req.TranscriptDir != "" {
		proc = newTranscriptProcess(w.executable, req.Workspace, req.TranscriptDir)
	} else {
		var err error
		if proc, err = newWorkerProcess(w.executable, req.Workspace); err != nil {
			return nil, unavailable(err.Error())
		}
	}
	err := proc.Start(ctx)
	if err == nil {
		return proc, nil
	}
	_ = proc.Close()
	if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return nil, &startFailure{result: classify(ctx, err)}
	}
	return nil, unavailable(fmt.Sprintf("start pi: %v", err))
}

// handshake activates exactly the requested model and settles the thinking
// level. It returns the session file pi reports.
func handshake(ctx context.Context, client *rpcClient, model modelName, thinking *thinkingOutcome) (string, *startFailure) {
	models, err := client.GetAvailableModels(ctx)
	if err != nil {
		return "", requestFailed(ctx, err)
	}
	if !slices.Contains(models, ModelProjection{Provider: model.provider, ID: model.id}) {
		reason := fmt.Sprintf("model %q is not in the available catalog; no fallback attempted", model.selector)
		return "", &startFailure{result: WorkerResult{Status: StatusUnavailable, Error: reason}}
	}
	if err := client.SetModel(ctx, model.provider, model.id); err != nil {
		return "", requestFailed(ctx, err)
	}
	baseline, failure := confirmState(ctx, client, model)
	if failure != nil {
		return "", failure
	}
	thinking.effective = baseline.ThinkingLevel
	if thinking.requested != "" {
		if failure := settleThinking(ctx, client, model, thinking); failure != nil {
			return "", failure
		}
	}
	return baseline.SessionFile, nil
}

// settleThinking applies the requested level, or the nearest one the model
// offers, and keeps Pi's default when neither can be set.
func settleThinking(ctx context.Context, client *rpcClient, model modelName, thinking *thinkingOutcome) *startFailure {
	baseline, requested := thinking.effective, thinking.requested
	levels, err := client.GetAvailableThinkingLevels(ctx)
	if err != nil {
		return requestFailed(ctx, err)
	}
	target, listed := requested, slices.Contains(levels, requested)
	if !listed {
		thinking.fallback = true
		nearest, ok := nearestThinkingLevel(levels, requested)
		if !ok || nearest == baseline {
			thinking.warning = thinkingFallbackWarning(requested, baseline, "unavailable")
			return nil
		}
		target = nearest
	}

	err = client.SetThinkingLevel(ctx, target)
	var rejected *thinkingLevelRejectedError
	if err != nil && !errors.As(err, &rejected) {
		return requestFailed(ctx, err)
	}
	confirmed, failure := confirmState(ctx, client, model)
	if failure != nil {
		return failure
	}
	if rejected != nil {
		if confirmed.ThinkingLevel != baseline {
			return contradicted(ctx, newProtocolError("rejected thinking change did not preserve Pi default"))
		}
		reason := "rejected"
		if !listed {
			reason = "unavailable"
		}
		thinking.fallback = true
		thinking.warning = thinkingFallbackWarning(requested, baseline, reason)
		return nil
	}
	if confirmed.ThinkingLevel != target {
		return contradicted(ctx, newProtocolError("get_state did not confirm requested thinking level"))
	}
	thinking.effective = target
	if !listed {
		thinking.warning = thinkingNearestWarning(requested, target)
	}
	return nil
}

// confirmState reads pi's state and checks the requested model is the active one.
func confirmState(ctx context.Context, client *rpcClient, model modelName) (sessionState, *startFailure) {
	state, err := client.GetState(ctx)
	if err != nil {
		return sessionState{}, requestFailed(ctx, err)
	}
	if err := validateStateModel(state, model.provider, model.id); err != nil {
		return sessionState{}, contradicted(ctx, err)
	}
	return state, nil
}

// requestFailed is a handshake request that did not succeed.
func requestFailed(ctx context.Context, err error) *startFailure {
	return &startFailure{result: classify(ctx, err), retryable: retryableStartupFailure(err)}
}

// contradicted is pi reporting a state that conflicts with what it was told.
// It is never retried.
func contradicted(ctx context.Context, err error) *startFailure {
	return &startFailure{result: classify(ctx, err)}
}

func retryableStartupFailure(err error) bool {
	var protocolErr *ProtocolError
	var readinessErr *ReadinessError
	var transportErr *transportError
	return errors.As(err, &transportErr) || errors.As(err, &readinessErr) || errors.As(err, &protocolErr)
}
