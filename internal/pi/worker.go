package pi

import "context"

// defaultWorker drives one worker through the host pi executable.
type defaultWorker struct {
	executable string
	// reserveFraction divides the time left before a deadline to get the share
	// kept for the wrap-up report. Zero means defaultReserveFraction.
	reserveFraction int
}

// New returns a Worker that launches the given host pi executable.
func New(executable string) Worker {
	return &defaultWorker{executable: executable}
}

// Run starts pi in the workspace, activates exactly the requested model, and
// takes turns until one ends with a final answer or continuing cannot help. It
// never falls back to another model.
func (w *defaultWorker) Run(ctx context.Context, req WorkerRequest) (result WorkerResult) {
	rep := newReport(req)
	if err := req.Validate(); err != nil {
		return rep.complete(WorkerResult{Status: StatusFailed, Error: err.Error()})
	}
	if err := ctx.Err(); err != nil {
		return rep.complete(classify(ctx, err))
	}
	model := modelName{selector: req.Model}
	model.provider, model.id, _ = SplitModelSelector(req.Model)

	debug := req.Debug.Worker(workerID(req.WorkerID))
	stopHeartbeat := func() {}
	defer func() {
		stopHeartbeat()
		debug.logTerminal("status="+string(result.Status), "total="+debug.elapsed())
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
	loop := turnLoop{client: started.client, report: rep, debug: debug, endCommands: started.proc.endCommands}
	return rep.complete(loop.run(ctx, work, req.Prompt))
}

// modelName is a requested provider/model selector and its two parts.
type modelName struct {
	selector, provider, id string
}

// workerID maps an unset worker identity onto worker 1.
func workerID(id int) int {
	return max(id, 1)
}
