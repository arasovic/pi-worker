package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/arasovic/pi-worker/internal/background"
)

// shownReportRunes is how much of a worker's report the status block shows
// before it points at --json.
const shownReportRunes = 160

// printSnapshot prints the state of one run: the stored document with --json,
// else a short table and, for a finished run, the check lines and the outcome.
// note goes to stderr, where it does not disturb a reader of stdout.
func (a *app) printSnapshot(format outputFormat, snap background.Snapshot, note string) int {
	a.printRunError(snap)
	if format == jsonOutput {
		if code := a.printJSON("run "+snap.RunID, snap); code != exitOK {
			return code
		}
	} else {
		a.printSnapshotBlock(snap)
	}
	if note != "" {
		fmt.Fprintln(a.stderr, note)
	}
	return exitOK
}

func (a *app) printSnapshotBlock(snap background.Snapshot) {
	table := tabwriter.NewWriter(a.stdout, 0, 4, 4, ' ', 0)
	fmt.Fprintf(table, "RUN ID\tSTARTED\tUPDATED\tSTATE\tWORKERS\tWORKSPACE\n")
	fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%d\t%s\n",
		snap.RunID,
		snap.AcceptedAt.Format(time.RFC3339),
		snap.UpdatedAt.Format(time.RFC3339),
		snap.State,
		len(snap.Workers),
		snap.Workspace)
	fmt.Fprintf(table, "WORKER\tSTATE\tMODEL\tANSWER\n")
	for _, worker := range snap.Workers {
		fmt.Fprintf(table, "%d\t%s\t%s\t%s\n", worker.WorkerID, worker.State, worker.Task.Model, workerAnswer(worker))
	}
	table.Flush()

	if extra := extraWorkerLines(snap); len(extra) > 0 {
		fmt.Fprintln(a.stdout)
		for _, line := range extra {
			fmt.Fprintln(a.stdout, line)
		}
	}
	if !snap.Terminal {
		return
	}
	outcome := ""
	if snap.Result != nil {
		a.printChecks(*snap.Result)
		outcome = string(snap.Result.Outcome)
	}
	if snap.Outcome != nil {
		outcome = string(*snap.Outcome)
	}
	if outcome != "" {
		fmt.Fprintf(a.stdout, "outcome=%s\n", outcome)
	}
}

// workerAnswer is the one-line ANSWER column: a finished worker's explanation,
// error or partial text, and for a running one its latest activity, which tells
// progress from a stall.
func workerAnswer(worker background.WorkerSnapshot) string {
	result := worker.Result
	if result == nil {
		if worker.Activity == nil {
			return ""
		}
		answer := fmt.Sprintf("active %s, %d tool calls", worker.Activity.LastEventAt.UTC().Format(time.RFC3339), worker.Activity.ToolCalls)
		if worker.Activity.LastTool != "" {
			answer += ", last " + worker.Activity.LastTool
		}
		return answer
	}
	answer := result.Explanation
	if answer == "" {
		answer = result.Error
	}
	if answer == "" {
		answer = result.PartialExplanation
	}
	return oneLine(answer)
}

// extraWorkerLines are the lines under the table for what the ANSWER column
// cannot carry: warnings, and the report of a worker whose column shows its
// error instead.
func extraWorkerLines(snap background.Snapshot) []string {
	var lines []string
	cut := false
	for _, worker := range snap.Workers {
		result := worker.Result
		if result == nil {
			continue
		}
		if result.Warning != "" {
			lines = append(lines, fmt.Sprintf("worker %d warning: %s", worker.WorkerID, result.Warning))
		}
		if result.PartialExplanation != "" && result.Explanation == "" && result.Error != "" {
			report := []rune(oneLine(result.PartialExplanation))
			if len(report) > shownReportRunes {
				report = append(report[:shownReportRunes], '…')
				cut = true
			}
			lines = append(lines, fmt.Sprintf("worker %d report: %s", worker.WorkerID, string(report)))
		}
	}
	if cut {
		lines = append(lines, fmt.Sprintf("full text: pi-worker runs status %s --json", snap.RunID))
	}
	return lines
}

func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}
