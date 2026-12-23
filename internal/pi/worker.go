package pi

import (
	"context"
	"fmt"
	"time"
)

// DefaultWorker drives one worker through the host pi executable.
type DefaultWorker struct {
	executable string
	// reserveFraction divides the time left before a deadline to get the share
	// kept for the wrap-up report. Zero means defaultReserveFraction.
	reserveFraction int
}

// New returns a Worker that launches the given host pi executable.
func New(executable string) Worker {
	return &DefaultWorker{executable: executable}
}

// Run starts pi in the workspace, activates exactly the requested model, and
// takes turns until one ends with a final answer or continuing cannot help. It
// never falls back to another model.
func (w *DefaultWorker) Run(ctx context.Context, req WorkerRequest) (result WorkerResult) {
	if req.Model == "" {
		return WorkerResult{Status: StatusFailed, Error: "model is required"}
	}
	rep := newReport(req)
	model, refusal := checkRequest(ctx, req)
	if refusal != nil {
		return rep.complete(*refusal)
	}

	debug := req.Debug.Worker(workerID(req.WorkerID))
	stopHeartbeat := func() {}
	defer func() {
		stopHeartbeat()
		debug.LogTerminal("status="+string(result.Status), "total="+debug.Elapsed().Round(time.Millisecond).String())
	}()
	started, failure := w.start(ctx, req, model, rep, debug)
	if failure != nil {
		return rep.complete(*failure)
	}
	stopHeartbeat = started.stopHeartbeat
	defer started.close()
	rep.logThinking(debug)

	work, cancel := w.workingContext(ctx)
	defer cancel()
	loop := turnLoop{client: started.client, controls: req.Controls, report: rep, debug: debug}
	return rep.complete(loop.run(ctx, work, req.Prompt))
}

// modelName is a requested provider/model selector and its two parts.
type modelName struct {
	selector, provider, id string
}

// checkRequest refuses a request that no pi process should be launched for.
func checkRequest(ctx context.Context, req WorkerRequest) (modelName, *WorkerResult) {
	refuse := func(reason string) (modelName, *WorkerResult) {
		return modelName{}, &WorkerResult{Status: StatusFailed, Error: reason}
	}
	if _, ok := ParseThinkingLevel(string(req.ThinkingLevel)); req.ThinkingLevel != "" && !ok {
		return refuse(fmt.Sprintf("invalid thinking level %q", req.ThinkingLevel))
	}
	if req.Prompt == "" {
		return refuse("prompt is required")
	}
	if req.Workspace == "" {
		return refuse("workspace is required")
	}
	provider, id, ok := SplitModelSelector(req.Model)
	if !ok {
		return refuse(fmt.Sprintf("invalid model selector %q: expected provider/model", req.Model))
	}
	if err := ctx.Err(); err != nil {
		ended := classify(ctx, err)
		return modelName{}, &ended
	}
	return modelName{selector: req.Model, provider: provider, id: id}, nil
}

// workerID maps an unset worker identity onto worker 1.
func workerID(id int) int {
	return max(id, 1)
}
