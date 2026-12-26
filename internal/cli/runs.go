package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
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

// runsCommand is one subcommand of "runs".
type runsCommand struct {
	name string
	// takesID requires one run id.
	takesID bool
	// flags lists what it accepts besides --json.
	flags []string
	act   func(*app, context.Context, runsOptions) int
}

var runsCommands = []runsCommand{
	{name: "list", act: (*app).listRuns},
	{name: "prune", flags: []string{"--keep", "--yes"}, act: (*app).pruneRuns},
	{name: "status", takesID: true, act: (*app).showStatus},
	{name: "wait", takesID: true, flags: []string{"--debug", "--timeout"}, act: (*app).waitForRun},
	{name: "cancel", takesID: true, act: (*app).cancelRun},
}

type runsOptions struct {
	command runsCommand
	format  outputFormat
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
	return func(ctx context.Context) int { return opts.command.act(a, ctx, opts) }, nil
}

func parseRunsArgs(args []string) (runsOptions, error) {
	opts := runsOptions{timeout: defaultRunsWaitTimeout}
	if len(args) == 0 {
		return opts, errors.New("runs requires a subcommand")
	}
	i := slices.IndexFunc(runsCommands, func(c runsCommand) bool { return c.name == args[0] })
	if i < 0 {
		return opts, fmt.Errorf("unknown runs command %q", args[0])
	}
	opts.command = runsCommands[i]

	var ids []string
	s := scanArgs(args[1:])
	for s.scan() {
		var err error
		switch s.name {
		case "--json":
			opts.format = jsonOutput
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
			if opts.command.takesID && !strings.HasPrefix(s.arg, "-") {
				ids = append(ids, s.arg)
				continue
			}
			err = s.unexpected()
		}
		if err != nil {
			return opts, err
		}
	}
	// Checked after the scan, so that a malformed flag is reported first.
	if err := opts.command.checkFlags(s.seen); err != nil {
		return opts, err
	}
	switch {
	case !opts.command.takesID:
	case len(ids) == 0:
		return opts, fmt.Errorf("runs %s requires a run id", opts.command.name)
	case len(ids) > 1:
		return opts, fmt.Errorf("runs %s takes one run id, got %d", opts.command.name, len(ids))
	default:
		opts.runID = ids[0]
	}
	return opts, nil
}

// checkFlags refuses a flag the subcommand does not take. --keep is required
// where it is taken, so that a prune always says how much it spares.
func (c runsCommand) checkFlags(given map[string]bool) error {
	for _, flag := range []string{"--debug", "--keep", "--yes", "--timeout"} {
		takes := slices.Contains(c.flags, flag)
		if given[flag] && !takes {
			return fmt.Errorf("flag %s is not valid with runs %s", flag, c.name)
		}
		if flag == "--keep" && takes && !given[flag] {
			return fmt.Errorf("runs %s requires --keep <n>", c.name)
		}
	}
	return nil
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

// listedRuns returns the runs on this machine, newest first, or the exit code
// with the reason reported.
func (a *app) listedRuns() ([]runlog.Run, int) {
	runsOnDisk, code := a.openHistory()
	if code != exitOK {
		return nil, code
	}
	runs, err := runsOnDisk.List()
	if err != nil {
		return nil, a.fail("%v", err)
	}
	return runs, exitOK
}

// listRuns prints the inventory. It writes nothing: no watermark moves and no
// interrupted-run warning is printed.
func (a *app) listRuns(_ context.Context, opts runsOptions) int {
	runs, code := a.listedRuns()
	if code != exitOK {
		return code
	}
	if opts.format == jsonOutput {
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
