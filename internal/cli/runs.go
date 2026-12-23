package cli

import (
	"context"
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

// runsSchemaVersion versions the documents of "runs list" and "runs prune".
const runsSchemaVersion = 1

// defaultRunsWaitTimeout bounds a "runs wait" given no --timeout. It matches
// the default bound of a run, which is what the wait stands in for. It never
// touches the run.
const defaultRunsWaitTimeout = 30 * time.Minute

type runsOptions struct {
	command string
	json    bool
	// debug streams the run's debug file while runs wait waits.
	debug bool
	// runID is the run that status, wait and cancel ask about.
	runID string
	// timeout bounds runs wait.
	timeout time.Duration
	// yes answers the prune question in advance.
	yes bool
	// keep is the number of newest runs prune never deletes.
	keep int
}

func (a *app) parseRuns(args []string) (action, error) {
	opts, err := parseRunsArgs(args)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) int {
		switch opts.command {
		case "list":
			return a.listRuns(opts)
		case "prune":
			return a.pruneRuns(ctx, opts)
		case "status":
			return a.showStatus(opts)
		case "wait":
			return a.waitForRun(ctx, opts)
		default:
			return a.cancelRun(opts)
		}
	}, nil
}

func parseRunsArgs(args []string) (runsOptions, error) {
	opts := runsOptions{timeout: defaultRunsWaitTimeout}
	if len(args) == 0 {
		return opts, errors.New("runs requires a subcommand")
	}
	switch args[0] {
	case "list", "prune", "status", "wait", "cancel":
		opts.command = args[0]
	default:
		return opts, fmt.Errorf("unknown runs command %q", args[0])
	}
	takesID := opts.command == "status" || opts.command == "wait" || opts.command == "cancel"

	var ids []string
	s := scanArgs(args[1:])
	for s.scan() {
		var err error
		switch s.name {
		case "--json":
			opts.json = true
			err = s.boolean()
		case "--yes":
			opts.yes = true
			err = s.boolean()
		case "--debug":
			opts.debug = true
			err = s.boolean()
		case "--keep":
			opts.keep, err = parseKeep(s)
		case "--timeout":
			opts.timeout, err = s.timeout()
		default:
			if takesID && !strings.HasPrefix(s.arg, "-") {
				ids = append(ids, s.arg)
				continue
			}
			err = s.unexpected()
		}
		if err != nil {
			return opts, err
		}
	}
	if err := checkRunsFlags(opts.command, s.seen); err != nil {
		return opts, err
	}
	if !takesID {
		return opts, nil
	}
	switch len(ids) {
	case 0:
		return opts, fmt.Errorf("runs %s requires a run id", opts.command)
	case 1:
		opts.runID = ids[0]
		return opts, nil
	default:
		return opts, fmt.Errorf("runs %s takes one run id, got %d", opts.command, len(ids))
	}
}

func parseKeep(s *argScanner) (int, error) {
	value, err := s.valueOnce()
	if err != nil {
		return 0, err
	}
	keep, err := strconv.Atoi(value)
	if err != nil || keep < 0 {
		return 0, fmt.Errorf("invalid keep %q: must be a non-negative integer", value)
	}
	return keep, nil
}

// checkRunsFlags refuses flags a subcommand does not take. It runs after the
// scan, so that a malformed flag is reported first.
func checkRunsFlags(command string, given map[string]bool) error {
	if given["--debug"] && command != "wait" {
		return fmt.Errorf("flag --debug is not valid with runs %s", command)
	}
	if command == "prune" && !given["--keep"] {
		return errors.New("runs prune requires --keep <n>")
	}
	refused := map[string][]string{
		"list":   {"--keep", "--yes", "--timeout"},
		"prune":  {"--timeout"},
		"status": {"--keep", "--yes", "--timeout"},
		"wait":   {"--keep", "--yes"},
		"cancel": {"--keep", "--yes", "--timeout"},
	}
	for _, flag := range refused[command] {
		if given[flag] {
			return fmt.Errorf("flag %s is not valid with runs %s", flag, command)
		}
	}
	return nil
}

// openHistory returns the history of the runs on this machine, or the exit
// code with the reason reported.
func (a *app) openHistory() (*history.History, int) {
	records, err := a.env.recordsDir()
	if err != nil {
		return nil, a.fail("determine records directory: %v", err)
	}
	legacy, err := a.env.legacyRoot()
	if err != nil {
		return nil, a.fail("list background runs: %v", err)
	}
	return history.New(records, legacy), exitOK
}

// listRuns prints the inventory. It writes nothing: no watermark moves and no
// interrupted-run warning is printed.
func (a *app) listRuns(opts runsOptions) int {
	runsOnDisk, code := a.openHistory()
	if code != exitOK {
		return code
	}
	runs, err := runsOnDisk.List()
	if err != nil {
		return a.fail("%v", err)
	}
	if opts.json {
		return a.printJSON("runs", struct {
			SchemaVersion int          `json:"schemaVersion"`
			Runs          []runlog.Run `json:"runs"`
		}{runsSchemaVersion, runs})
	}
	if len(runs) == 0 {
		fmt.Fprintln(a.stdout, "no runs recorded")
		return exitOK
	}
	printRunTable(a.stdout, runs)
	return exitOK
}

// printRunTable prints one aligned line per run, in the order given.
func printRunTable(w io.Writer, runs []runlog.Run) {
	table := tabwriter.NewWriter(w, 0, 4, 4, ' ', 0)
	fmt.Fprintln(table, "RUN ID\tSTARTED\tOUTCOME\tTASKS\tWORKSPACE")
	for _, run := range runs {
		fmt.Fprintf(table, "%s\t%s\t%s\t%d\t%s\n", run.RunID, run.StartedAt, run.Outcome, run.Tasks, run.Workspace)
	}
	table.Flush()
}
