package cli

import (
	"context"
	"fmt"

	"github.com/arasovic/pi-worker/internal/history"
)

// pruneRuns deletes all but the newest runs. It plans on the listing that
// "runs list" shows, asks, checks that the plan still holds and deletes.
func (a *app) pruneRuns(ctx context.Context, opts runsOptions) int {
	// Refuse before anything is read when nobody can answer: a JSON caller
	// must never get a question.
	if !opts.yes && (opts.format == jsonOutput || !a.env.isTerminal()) {
		fmt.Fprintln(a.stderr, "pi-worker: runs prune needs --yes when it cannot ask")
		return exitUsage
	}
	runsOnDisk, code := a.openHistory()
	if code != exitOK {
		return code
	}
	plan, err := runsOnDisk.Plan(opts.keep)
	if err != nil {
		return a.fail("%v", err)
	}
	defer plan.Close()

	// A cancelled context is never reported as a finished prune, not even
	// with nothing to delete.
	if len(plan.Runs()) == 0 && opts.format == humanOutput && ctx.Err() == nil {
		fmt.Fprintln(a.stdout, "nothing to prune")
		return exitOK
	}
	// Pin comes before the question, so that nothing can redirect a delete
	// while the answer is awaited.
	if err := plan.Pin(); err != nil {
		return a.fail("%v", err)
	}
	if len(plan.Runs()) > 0 && !opts.yes {
		if code, proceed := a.confirmPrune(ctx, opts, plan); !proceed {
			return code
		}
	}
	if ctx.Err() != nil {
		return a.reportCancelledPrune(opts, plan.Outcome())
	}
	code = a.deletePlanned(ctx, opts, plan)
	// The last look at ctx: a cancel that arrives while the result is printed
	// is not reported, because the work is done.
	if ctx.Err() != nil {
		return a.reportCancelledPrune(opts, plan.Outcome())
	}
	if opts.format == jsonOutput {
		if failed := a.printPruneDocument(plan.Outcome()); failed != exitOK {
			return failed
		}
		return code
	}
	a.printPruneSummary(plan.Outcome())
	return code
}

// confirmPrune shows the plan on stderr and asks. After a yes it lists again,
// because the answer may have taken long, and refuses if the selection changed.
// proceed is false when the command is over, with code as its result.
func (a *app) confirmPrune(ctx context.Context, opts runsOptions, plan *history.Plan) (code int, proceed bool) {
	printRunTable(a.stderr, plan.Runs())
	yes, err := a.confirm(ctx, fmt.Sprintf("delete %d run records? [y/N] ", len(plan.Runs())))
	if err != nil {
		return a.reportCancelledPrune(opts, plan.Outcome()), false
	}
	if !yes {
		fmt.Fprintln(a.stdout, "nothing deleted")
		return exitOK, false
	}
	same, err := plan.Refresh(ctx)
	switch {
	case ctx.Err() != nil:
		return a.reportCancelledPrune(opts, plan.Outcome()), false
	case err != nil:
		return a.fail("runs prune retry: %v", err), false
	case !same:
		return a.fail("runs prune retry: selection changed"), false
	}
	return exitOK, true
}

// deletePlanned deletes the planned runs and reports each as it goes. The human
// lines go out one by one, so an interrupted prune has said what it did.
func (a *app) deletePlanned(ctx context.Context, opts runsOptions, plan *history.Plan) (code int) {
	plan.Delete(ctx, func(result history.Result) {
		switch {
		case result.Fate == history.Failed:
			code = a.fail("delete %s: %v", result.RunID, result.Err)
		case opts.format == jsonOutput:
		case result.Fate == history.Spared:
			fmt.Fprintf(a.stdout, "kept %s\n", result.RunID)
		default:
			fmt.Fprintf(a.stdout, "deleted %s\n", result.RunID)
		}
	})
	return code
}

func (a *app) reportCancelledPrune(opts runsOptions, outcome history.Outcome) int {
	if opts.format == jsonOutput {
		if code := a.printPruneDocument(outcome); code != exitOK {
			return code
		}
	}
	return a.fail("runs prune cancelled")
}

func (a *app) printPruneDocument(outcome history.Outcome) int {
	return a.printJSON("prune", struct {
		SchemaVersion  int      `json:"schemaVersion"`
		Deleted        []string `json:"deleted"`
		KeptNewest     int      `json:"keptNewest"`
		KeptRunning    []string `json:"keptRunning"`
		KeptUnreadable []string `json:"keptUnreadable"`
	}{
		SchemaVersion:  runsSchemaVersion,
		Deleted:        orEmpty(outcome.Deleted),
		KeptNewest:     outcome.KeptNewest,
		KeptRunning:    orEmpty(outcome.KeptRunning),
		KeptUnreadable: orEmpty(outcome.KeptUnreadable),
	})
}

// printPruneSummary names only the kinds of run that were kept. An unreadable
// run is never called running.
func (a *app) printPruneSummary(outcome history.Outcome) {
	fmt.Fprintf(a.stdout, "kept %d newest", outcome.KeptNewest)
	if n := len(outcome.KeptRunning); n > 0 {
		fmt.Fprintf(a.stdout, ", %d still running", n)
	}
	if n := len(outcome.KeptUnreadable); n > 0 {
		fmt.Fprintf(a.stdout, ", %d unreadable", n)
	}
	fmt.Fprintln(a.stdout)
}
