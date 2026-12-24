package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/gitchange"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
)

const renderedID = "20260926T222744Z-7099"

// waited renders snap as `runs wait` prints a finished run.
func waited(snap snapshot.Snapshot, format outputFormat) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := newTestCLI().app(nil, &stdout, &stderr).printWaited(runsOptions{format: format}, snap)
	return code, stdout.String(), stderr.String()
}

// TestStatusTable pins the table of a run in flight: the answer column of each
// kind of worker, and below it what the column cannot carry, with a long
// report cut between runes.
func TestStatusTable(t *testing.T) {
	at := time.Date(2026, 9, 26, 21, 40, 12, 0, time.UTC)
	worker := func(id int, activity *pi.Activity, result *pi.WorkerResult) snapshot.Worker {
		return snapshot.Worker{WorkerID: id, State: snapshot.WorkerRunning, Task: run.TaskProjection{Model: "acme/m-1"}, Activity: activity, Result: result}
	}
	report := func(text string) *pi.WorkerResult {
		return &pi.WorkerResult{Error: "timed out", PartialExplanation: text}
	}
	long := strings.Repeat("漢", shownReportRunes+1)
	warned := report(long)
	warned.Warning = "stopping took 5ms"
	snap := snapshot.Snapshot{RunID: renderedID, State: snapshot.RunRunning, AcceptedAt: at, UpdatedAt: at.Add(time.Minute), Workspace: "/ws",
		Workers: []snapshot.Worker{
			worker(1, &pi.Activity{LastEventAt: at, LastTool: "bash", ToolCalls: 34}, nil),
			worker(2, &pi.Activity{LastEventAt: at}, nil),
			worker(3, nil, nil),
			worker(4, nil, warned),
			worker(5, &pi.Activity{LastEventAt: at}, &pi.WorkerResult{Explanation: "the answer\nwrapped", PartialExplanation: "not shown"}),
			worker(6, nil, &pi.WorkerResult{PartialExplanation: "only a partial text"}),
			worker(7, nil, report(long[:len("漢")*shownReportRunes])),
			worker(8, nil, report(long)),
		}}

	cut := strings.Repeat("漢", shownReportRunes)
	want := "RUN ID                   STARTED                 UPDATED                 STATE      WORKERS    WORKSPACE\n" +
		renderedID + "    2026-09-26T21:40:12Z    2026-09-26T21:41:12Z    running    8          /ws\n" +
		"WORKER                   STATE                   MODEL                   ANSWER\n" +
		"1                        running                 acme/m-1                active 2026-09-26T21:40:12Z, 34 tool calls, last bash\n" +
		"2                        running                 acme/m-1                active 2026-09-26T21:40:12Z, 0 tool calls\n" +
		"3                        running                 acme/m-1                \n" +
		"4                        running                 acme/m-1                timed out\n" +
		"5                        running                 acme/m-1                the answer wrapped\n" +
		"6                        running                 acme/m-1                only a partial text\n" +
		"7                        running                 acme/m-1                timed out\n" +
		"8                        running                 acme/m-1                timed out\n" +
		"\nworker 4 warning: stopping took 5ms\n" +
		"worker 4 report: " + cut + "…\n" +
		"worker 7 report: " + cut + "\n" +
		"worker 8 report: " + cut + "…\n" +
		"full text: pi-worker runs status " + renderedID + " --json\n"
	var stdout, stderr bytes.Buffer
	code := newTestCLI().app(nil, &stdout, &stderr).printSnapshot(humanOutput, snap, "a note")
	if code != 0 || stderr.String() != "a note\n" || stdout.String() != want {
		t.Errorf("printSnapshot = (%d, %q), table =\n%s\nwant\n%s", code, stderr.String(), stdout.String(), want)
	}
}

// TestFinishedRunRendering pins what `runs wait` prints for each shape a
// finished snapshot can have. The stored outcome decides the exit code: the
// supervisor may have failed a run whose workers all completed.
func TestFinishedRunRendering(t *testing.T) {
	internal, completed, failed := contracts.OutcomeInternalError, contracts.OutcomeCompleted, contracts.RunFailed
	answered := &pi.WorkerResult{Status: pi.StatusCompleted, Explanation: "done"}
	result := func(outcome contracts.Outcome) *run.Result {
		return &run.Result{Status: contracts.RunCompleted, Outcome: outcome, Workers: []pi.WorkerResult{*answered},
			Verification: &run.Verification{}, Changes: &gitchange.Changes{Omitted: "why"}}
	}
	base := snapshot.Snapshot{RunID: renderedID, Terminal: true,
		Workers: []snapshot.Worker{{WorkerID: 1, State: snapshot.WorkerCompleted, Result: answered}}}
	const checks = "verification: ok\nchanges: omitted: why\n"
	for _, test := range []struct {
		name   string
		change func(*snapshot.Snapshot)
		code   int
		// tail ends stdout. table says whether the table precedes it.
		tail  string
		table bool
	}{
		{name: "a result", change: func(s *snapshot.Snapshot) { s.Result, s.Outcome, s.Error = result(internal), &internal, "broke" },
			code: 9, tail: "worker 1: done\n" + checks + "outcome=internal-error\n"},
		{name: "the stored outcome wins", change: func(s *snapshot.Snapshot) { s.Result, s.Outcome = result(completed), &internal },
			code: 9, tail: checks + "outcome=completed\n"},
		{name: "a result alone", change: func(s *snapshot.Snapshot) { s.Result = result(completed) },
			code: 0, tail: checks + "outcome=completed\n"},
		{name: "no result", change: func(s *snapshot.Snapshot) { s.Outcome, s.Error = &internal, "broke" },
			code: 9, tail: "done\noutcome=internal-error\n", table: true},
		{name: "a status alone", change: func(s *snapshot.Snapshot) { s.Status = &failed },
			code: 5, tail: "done\n", table: true},
		{name: "nothing", change: func(*snapshot.Snapshot) {}, code: 9, tail: "done\n", table: true},
	} {
		snap := base
		test.change(&snap)
		wantStderr := ""
		if snap.Error != "" {
			wantStderr = "pi-worker: " + snap.Error + "\n"
		}
		code, stdout, stderr := waited(snap, humanOutput)
		if code != test.code || stderr != wantStderr || !strings.HasSuffix(stdout, test.tail) || strings.HasPrefix(stdout, "RUN ID") != test.table {
			t.Errorf("%s: (%d, %q, %q), want exit %d ending %q", test.name, code, stdout, stderr, test.code, test.tail)
		}
		// --json prints the stored snapshot as it is.
		document, err := json.Marshal(snap)
		if err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr = waited(snap, jsonOutput)
		if code != test.code || stderr != wantStderr || stdout != string(document)+"\n" {
			t.Errorf("%s as JSON: (%d, %q, %q), want %s", test.name, code, stdout, stderr, document)
		}
	}
}
