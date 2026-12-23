package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/arasovic/pi-worker/internal/history"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// runsSchemaVersion is the runs list document's own version: the
// shape of the {"schemaVersion":1,"runs":[...]} document the --json
// output renders, not the run record's version and not the run
// result's — each document versions itself.
const runsSchemaVersion = 1

type runsOptions struct {
	command string
	json    bool
	// debug streams a waited run's debug file to stderr while it waits.
	// Only runs wait takes it.
	debug bool
	// runID is the identity a status, wait, or cancel asks about. These
	// commands take exactly one, and take it by name: an identity no run is
	// recorded under is a usage error, not a state to report.
	runID string
	// timeout is a wait's own bound: how long it may keep reading a run
	// before it reports the latest state it saw and stops waiting. It is
	// defaulted by the parser, because a wait that named no bound still
	// has one.
	timeout time.Duration
	// yes answers the deletion prompt up front: prune runs without
	// asking, whatever the terminal state is.
	yes bool
	// keep is the prune cutoff: the newest keep entries stay, whatever
	// their outcome. keepSet reports that the flag appeared, because 0
	// is a legal value and "absent" must stay distinguishable from it.
	keep    int
	keepSet bool
}

// runsCommand executes the run record commands. runs list is the
// read-only inventory; runs prune deletes records — the first code in
// the product that removes anything a run did not itself create — and
// carries its own, careful, delete path in runsPruneCommand.
func runsCommand(parent context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	opts, err := parseRunsArgs(args)
	if err != nil {
		fmt.Fprintf(stderr, "pi-worker: %v\n", err)
		printUsage(stderr)
		return 2
	}

	switch opts.command {
	case "list":
		return runsListCommand(parent, opts, stdout, stderr)
	case "prune":
		return runsPruneCommand(parent, opts, stdin, stdout, stderr)
	case "status":
		return runsStatusCommand(parent, opts, stdout, stderr)
	case "wait":
		return runsWaitCommand(parent, opts, stdout, stderr)
	case "cancel":
		return runsCancelCommand(parent, opts, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "pi-worker: unknown runs command %q\n", opts.command)
		printUsage(stderr)
		return 2
	}
}

// newHistory returns the history of the runs under dir and bgRoot, read through
// this package's list seams.
func newHistory(dir, bgRoot string) *history.History {
	h := history.New(dir, bgRoot)
	h.ListRecords, h.ListRunDirs = runlogList, backgroundListRuns
	return h
}

// runsListCommand executes the read-only runs list command. It writes nothing:
// no watermark moves and no interrupted-run warning is printed.
func runsListCommand(parent context.Context, opts runsOptions, stdout, stderr io.Writer) int {
	dir, err := runlogDir()
	if err != nil {
		fmt.Fprintf(stderr, "pi-worker: determine records directory: %v\n", err)
		return 9
	}
	bgRoot, err := backgroundRoot()
	if err != nil {
		fmt.Fprintf(stderr, "pi-worker: list background runs: %v\n", err)
		return 9
	}
	runs, err := newHistory(dir, bgRoot).List()
	if err != nil {
		fmt.Fprintf(stderr, "pi-worker: %v\n", err)
		return 9
	}

	if opts.json {
		output := struct {
			SchemaVersion int          `json:"schemaVersion"`
			Runs          []runlog.Run `json:"runs"`
		}{
			SchemaVersion: runsSchemaVersion,
			Runs:          runs,
		}
		data, err := json.Marshal(output)
		if err != nil {
			fmt.Fprintf(stderr, "pi-worker: encode runs: %v\n", err)
			return 9
		}
		fmt.Fprintln(stdout, string(data))
		return 0
	}

	if len(runs) == 0 {
		fmt.Fprintln(stdout, "no runs recorded")
		return 0
	}
	renderRunTable(stdout, runs)
	return 0
}

// renderRunTable writes the aligned one-line-per-run table both runs
// commands display: the header row and one row per run, newest first
// as the reader returned them. runs prune renders it to stderr so the
// prompt shows what it is about to delete before it asks.
func renderRunTable(w io.Writer, runs []runlog.Run) {
	tab := tabwriter.NewWriter(w, 0, 4, 4, ' ', 0)
	fmt.Fprintln(tab, "RUN ID\tSTARTED\tOUTCOME\tTASKS\tWORKSPACE")
	for _, run := range runs {
		fmt.Fprintf(tab, "%s\t%s\t%s\t%d\t%s\n", run.RunID, run.StartedAt, run.Outcome, run.Tasks, run.Workspace)
	}
	tab.Flush()
}

// runsPruneCommand deletes runs: it plans on the same listing runs list shows,
// shows the plan, asks, checks the plan still holds, and deletes.
func runsPruneCommand(parent context.Context, opts runsOptions, stdin io.Reader, stdout, stderr io.Writer) int {
	// Both modes that cannot ask refuse before anything is read.
	if !opts.yes && (opts.json || !stdinIsTerminal()) {
		fmt.Fprintln(stderr, "pi-worker: runs prune needs --yes when it cannot ask")
		return 2
	}

	dir, err := runlogDir()
	if err != nil {
		fmt.Fprintf(stderr, "pi-worker: determine records directory: %v\n", err)
		return 9
	}
	bgRoot, err := backgroundRoot()
	if err != nil {
		fmt.Fprintf(stderr, "pi-worker: list background runs: %v\n", err)
		return 9
	}
	plan, err := newHistory(dir, bgRoot).Plan(opts.keep)
	if err != nil {
		fmt.Fprintf(stderr, "pi-worker: %v\n", err)
		return 9
	}
	defer plan.Close()

	// Nothing selected is not an error. A cancelled context still must not
	// be reported as a finished prune.
	if len(plan.Runs) == 0 {
		if parent.Err() != nil {
			return cancelledPrune(stdout, stderr, opts, plan.Outcome)
		}
		if opts.json {
			return renderPruneDocument(stdout, stderr, plan.Outcome)
		}
		fmt.Fprintln(stdout, "nothing to prune")
		return 0
	}

	// Pin comes before the question, so nothing can redirect a delete while
	// the answer is awaited.
	if err := plan.Pin(); err != nil {
		fmt.Fprintf(stderr, "pi-worker: %v\n", err)
		return 9
	}

	if !opts.yes {
		// Listing and question go to stderr, so a person who redirected
		// stdout still sees them.
		renderRunTable(stderr, plan.Runs)
		fmt.Fprintf(stderr, "delete %d run records? [y/N] ", len(plan.Runs))
		// The read cannot be unblocked. On cancel the goroutine stays
		// until the process exits; its channel is buffered.
		answerCh := make(chan string, 1)
		go func() {
			answer, err := bufio.NewReader(stdin).ReadString('\n')
			if err != nil && !errors.Is(err, io.EOF) {
				// An unreadable stdin counts as no answer.
				answer = ""
			}
			answerCh <- strings.ToLower(strings.TrimSpace(answer))
		}()
		select {
		case <-parent.Done():
			return cancelledPrune(stdout, stderr, opts, plan.Outcome)
		case answer := <-answerCh:
			if answer != "y" && answer != "yes" {
				if parent.Err() != nil {
					return cancelledPrune(stdout, stderr, opts, plan.Outcome)
				}
				fmt.Fprintln(stdout, "nothing deleted")
				return 0
			}
		}

		if parent.Err() != nil {
			return cancelledPrune(stdout, stderr, opts, plan.Outcome)
		}
		// The answer may have taken long: delete only if a new listing
		// selects the same runs.
		same, err := plan.Refresh(parent)
		if parent.Err() != nil {
			return cancelledPrune(stdout, stderr, opts, plan.Outcome)
		}
		if err != nil {
			fmt.Fprintf(stderr, "pi-worker: runs prune retry: %v\n", err)
			return 9
		}
		if !same {
			fmt.Fprintln(stderr, "pi-worker: runs prune retry: selection changed")
			return 9
		}
	}

	if parent.Err() != nil {
		return cancelledPrune(stdout, stderr, opts, plan.Outcome)
	}

	code := 0
	plan.Delete(parent, func(result history.Result) {
		switch {
		case result.Fate == history.Failed:
			fmt.Fprintf(stderr, "pi-worker: delete %s: %v\n", result.RunID, result.Err)
			code = 9
		case opts.json:
		case result.Fate == history.Spared:
			fmt.Fprintf(stdout, "kept %s\n", result.RunID)
		default:
			fmt.Fprintf(stdout, "deleted %s\n", result.RunID)
		}
	})

	// A cancel that arrives during the final output below is not reported:
	// the work is done by then.
	if parent.Err() != nil {
		return cancelledPrune(stdout, stderr, opts, plan.Outcome)
	}

	outcome := plan.Outcome
	if opts.json {
		if docCode := renderPruneDocument(stdout, stderr, outcome); docCode != 0 {
			return docCode
		}
		return code
	}
	fmt.Fprintf(stdout, "kept %d newest", outcome.KeptNewest)
	if len(outcome.KeptRunning) > 0 {
		fmt.Fprintf(stdout, ", %d still running", len(outcome.KeptRunning))
	}
	if len(outcome.KeptUnreadable) > 0 {
		fmt.Fprintf(stdout, ", %d unreadable", len(outcome.KeptUnreadable))
	}
	fmt.Fprintln(stdout)
	return code
}

// pruneDocument is the runs prune JSON document's shape. It is this
// command family's own document and versions itself with
// runsSchemaVersion, like runs list's. The two kept arrays hold
// different classes of spared record: keptRunning the runs still
// running, keptUnreadable the records that could not be read — their
// file changed within the grace window, or its timestamp could not be
// read at all.
type pruneDocument struct {
	SchemaVersion  int      `json:"schemaVersion"`
	Deleted        []string `json:"deleted"`
	KeptNewest     int      `json:"keptNewest"`
	KeptRunning    []string `json:"keptRunning"`
	KeptUnreadable []string `json:"keptUnreadable"`
}

// cancelledPrune reports a prune stopped by a finished context:
// nothing further is deleted, what was already deleted stays deleted
// and is reported — the human mode printed one deleted line per record
// as it went, and the --json document carries the deleted ids — and
// the exit is 9 with the verbatim message on stderr, the same exit
// code a delete failure uses.
func cancelledPrune(stdout, stderr io.Writer, opts runsOptions, outcome history.Outcome) int {
	if opts.json {
		if docCode := renderPruneDocument(stdout, stderr, outcome); docCode != 0 {
			return docCode
		}
	}
	fmt.Fprintln(stderr, "pi-worker: runs prune cancelled")
	return 9
}

// renderPruneDocument writes the prune document: one line on stdout,
// and the three arrays always arrays — empty, never null, whether
// nothing was deleted, no running run was spared, or nothing unreadable
// was spared.
func renderPruneDocument(stdout, stderr io.Writer, outcome history.Outcome) int {
	deleted, keptRunning, keptUnreadable := outcome.Deleted, outcome.KeptRunning, outcome.KeptUnreadable
	if deleted == nil {
		deleted = []string{}
	}
	if keptRunning == nil {
		keptRunning = []string{}
	}
	if keptUnreadable == nil {
		keptUnreadable = []string{}
	}
	output := pruneDocument{
		SchemaVersion:  runsSchemaVersion,
		Deleted:        deleted,
		KeptNewest:     outcome.KeptNewest,
		KeptRunning:    keptRunning,
		KeptUnreadable: keptUnreadable,
	}
	data, err := json.Marshal(output)
	if err != nil {
		fmt.Fprintf(stderr, "pi-worker: encode prune: %v\n", err)
		return 9
	}
	fmt.Fprintln(stdout, string(data))
	return 0
}

func parseRunsArgs(args []string) (runsOptions, error) {
	opts := runsOptions{}
	if len(args) == 0 {
		return opts, errors.New("runs requires a subcommand")
	}
	switch args[0] {
	case "list", "prune", "status", "wait", "cancel":
		opts.command = args[0]
	default:
		return opts, fmt.Errorf("unknown runs command %q", args[0])
	}
	// A wait always has a bound, whether or not the caller named one, so
	// the default is carried from here rather than applied at the read:
	// the number the command reports when it runs out is the number it
	// actually waited to.
	opts.timeout = defaultRunsWaitTimeout

	// Identity arguments, in the order they appeared. Only the two read
	// commands can take one, and only one: a second is a mistake the
	// caller has to fix, never something to pick a side of.
	var identities []string

	seen := map[string]bool{}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		name, value, hasValue := strings.Cut(arg, "=")
		switch name {
		case "--json":
			if hasValue {
				return opts, fmt.Errorf("flag %s does not take a value", name)
			}
			if seen[name] {
				return opts, fmt.Errorf("flag %s specified more than once", name)
			}
			seen[name] = true
			opts.json = true
		case "--yes":
			// Value-less exactly like --json: an answered prompt has no
			// value of its own.
			if hasValue {
				return opts, fmt.Errorf("flag %s does not take a value", name)
			}
			if seen[name] {
				return opts, fmt.Errorf("flag %s specified more than once", name)
			}
			seen[name] = true
			opts.yes = true
		case "--debug":
			if hasValue {
				return opts, fmt.Errorf("flag %s does not take a value", name)
			}
			if seen[name] {
				return opts, fmt.Errorf("flag %s specified more than once", name)
			}
			seen[name] = true
			opts.debug = true
		case "--keep":
			// Valued exactly like --timeout: both spellings --keep 3 and
			// --keep=3 are accepted, and a repeat is rejected with the
			// same wording.
			if !hasValue {
				if i+1 >= len(args) {
					return opts, fmt.Errorf("flag %s requires a value", name)
				}
				i++
				value = args[i]
			}
			if seen[name] {
				return opts, fmt.Errorf("flag %s specified more than once", name)
			}
			seen[name] = true
			keep, err := strconv.Atoi(value)
			if err != nil || keep < 0 {
				return opts, fmt.Errorf("invalid keep %q: must be a non-negative integer", value)
			}
			opts.keep = keep
			opts.keepSet = true
		case "--timeout":
			// Valued exactly like --keep: both spellings --timeout 30s and
			// --timeout=30s are accepted, and a repeat is rejected with the
			// same wording. It is a wait's bound, so the same duration a
			// run's --timeout takes is what it holds a wait to.
			if !hasValue {
				if i+1 >= len(args) {
					return opts, fmt.Errorf("flag %s requires a value", name)
				}
				i++
				value = args[i]
			}
			if seen[name] {
				return opts, fmt.Errorf("flag %s specified more than once", name)
			}
			seen[name] = true
			duration, err := time.ParseDuration(value)
			if err != nil {
				return opts, fmt.Errorf("invalid timeout %q: %v", value, err)
			}
			if duration <= 0 {
				return opts, fmt.Errorf("invalid timeout %q: must be positive", value)
			}
			opts.timeout = duration
		default:
			if strings.HasPrefix(arg, "-") {
				return opts, fmt.Errorf("unknown flag %q", arg)
			}
			if opts.command == "status" || opts.command == "wait" || opts.command == "cancel" {
				identities = append(identities, arg)
				continue
			}
			return opts, fmt.Errorf("unexpected argument %q", arg)
		}
	}

	if opts.debug && opts.command != "wait" {
		return opts, fmt.Errorf("flag --debug is not valid with runs %s", opts.command)
	}

	switch opts.command {
	case "prune":
		if !opts.keepSet {
			return opts, errors.New("runs prune requires --keep <n>")
		}
		if seen["--timeout"] {
			return opts, fmt.Errorf("flag --timeout is not valid with runs prune")
		}
	case "list":
		// The two prune-only flags stay prune-only: runs list --keep 3
		// is a usage error, not a silently ignored flag.
		if opts.keepSet {
			return opts, fmt.Errorf("flag --keep is not valid with runs list")
		}
		if opts.yes {
			return opts, fmt.Errorf("flag --yes is not valid with runs list")
		}
		if seen["--timeout"] {
			return opts, fmt.Errorf("flag --timeout is not valid with runs list")
		}
	case "status", "wait":
		// The prune-only flags and the wait's own bound stay what they
		// are: a status waits for nothing, so it has no bound to set, and
		// neither command deletes anything, so neither takes --keep or
		// --yes.
		if opts.keepSet {
			return opts, fmt.Errorf("flag --keep is not valid with runs %s", opts.command)
		}
		if opts.yes {
			return opts, fmt.Errorf("flag --yes is not valid with runs %s", opts.command)
		}
		if opts.command == "status" && seen["--timeout"] {
			return opts, fmt.Errorf("flag --timeout is not valid with runs status")
		}
		switch len(identities) {
		case 0:
			return opts, fmt.Errorf("runs %s requires a run id", opts.command)
		case 1:
			opts.runID = identities[0]
		default:
			return opts, fmt.Errorf("runs %s takes one run id, got %d", opts.command, len(identities))
		}
	case "cancel":
		// Cancel is a one-shot signal request. It has no wait bound and
		// never takes either of the prune-only flags.
		if opts.keepSet {
			return opts, fmt.Errorf("flag --keep is not valid with runs cancel")
		}
		if opts.yes {
			return opts, fmt.Errorf("flag --yes is not valid with runs cancel")
		}
		if seen["--timeout"] {
			return opts, fmt.Errorf("flag --timeout is not valid with runs cancel")
		}
		switch len(identities) {
		case 0:
			return opts, errors.New("runs cancel requires a run id")
		case 1:
			opts.runID = identities[0]
		default:
			return opts, fmt.Errorf("runs cancel takes one run id, got %d", len(identities))
		}
	}

	return opts, nil
}
