// Package cli is the pi-worker command line. It parses one command, runs it and
// renders what happened on stdout and stderr.
package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/arasovic/pi-worker/internal/background"
)

// app is one invocation: its streams and what it takes from the machine.
type app struct {
	stdin          io.Reader
	stdout, stderr io.Writer
	env            environment
}

func newApp(stdin io.Reader, stdout, stderr io.Writer, env environment) *app {
	return &app{stdin: stdin, stdout: textWriter{stdout}, stderr: textWriter{stderr}, env: env}
}

// command is one top-level command.
type command struct {
	name, help string
	// parse reads the arguments, and any input the command needs before its
	// work starts. It runs with the default Ctrl-C behaviour.
	parse func(*app, []string) (action, error)
	// helpFirstOnly takes -h and --help only as the first argument, because
	// a later one can be the value of a flag.
	helpFirstOnly bool
	// instant keeps the default Ctrl-C behaviour for the action too.
	instant bool
}

// action does the work of a parsed command and returns the exit code. ctx ends
// on SIGINT, SIGTERM or SIGHUP.
type action func(ctx context.Context) int

var commands = []command{
	{name: "run", help: runHelp, parse: (*app).parseRun, helpFirstOnly: true},
	{name: "runs", help: runsHelp, parse: (*app).parseRuns},
	{name: "worktrees", help: worktreesHelp, parse: (*app).parseWorktrees},
	{name: "models", help: modelsHelp, parse: (*app).parseModels},
	{name: "doctor", help: doctorHelp, parse: (*app).parseDoctor},
	{name: "config", help: configHelp, parse: (*app).parseConfig},
	{name: "skill", help: skillHelp, parse: (*app).parseSkill},
	{name: "version", help: versionHelp, parse: (*app).parseVersion, instant: true},
}

// Main runs one pi-worker command line and returns its exit code.
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	// A role child is this binary started with a private token as its first
	// argument, so the token is taken before any command is looked up.
	if len(args) > 0 {
		if handled, code := background.DispatchRole(args[0], stderr); handled {
			return code
		}
	}
	return newApp(stdin, stdout, stderr, systemEnvironment()).run(args)
}

// run runs one command line. When output of the command was lost, for example on
// a full disk, it says so and does not end as a success.
func (a *app) run(args []string) int {
	stdout := &checkedWriter{Writer: a.stdout}
	a.stdout = stdout
	code := a.dispatch(args)
	if stdout.err != nil {
		return cmp.Or(code, a.fail("%v", stdout.err))
	}
	return code
}

func (a *app) dispatch(args []string) int {
	if len(args) == 0 {
		printUsage(a.stderr)
		return exitUsage
	}
	name := args[0]
	switch name {
	case "-h", "--help":
		printUsage(a.stdout)
		return exitOK
	case "--version":
		name = "version"
	}
	i := slices.IndexFunc(commands, func(c command) bool { return c.name == name })
	if i < 0 {
		fmt.Fprintf(a.stderr, "pi-worker: unknown command %q\n", args[0])
		printUsage(a.stderr)
		return exitUsage
	}
	cmd := commands[i]
	if cmd.asksForHelp(args[1:]) {
		fmt.Fprint(a.stdout, cmd.help)
		return exitOK
	}
	// Signals are intercepted only after parse: reading a prompt from stdin
	// has nothing to clean up, so Ctrl-C must end the process at once.
	act, err := cmd.parse(a, args[1:])
	if err != nil {
		return a.reportInputError(err)
	}
	ctx := context.Background()
	if !cmd.instant {
		var stop context.CancelFunc
		ctx, stop = a.env.signalContext()
		defer stop()
	}
	return act(ctx)
}

// asksForHelp reports whether args, those after the command name, ask for help:
// first, or after a subcommand as in "config set --help".
func (c command) asksForHelp(args []string) bool {
	isHelp := func(arg string) bool { return arg == "-h" || arg == "--help" }
	if len(args) > 0 && isHelp(args[0]) {
		return true
	}
	return !c.helpFirstOnly && len(args) > 1 && isHelp(args[1])
}

// reportInputError says why a command line or its input was refused.
func (a *app) reportInputError(err error) int {
	fmt.Fprintf(a.stderr, "pi-worker: %v\n", err)
	var configErr *configLoadError
	switch {
	case errors.As(err, &configErr):
		return exitInternal
	case errors.Is(err, errNoRunModel):
		// The command line was legal and only a setting is missing, so the
		// remedy replaces the usage text.
		fmt.Fprintln(a.stderr, "pass --model <provider/model> on this run, or set a default once with: pi-worker config set default-model <provider/model>")
		fmt.Fprintln(a.stderr, "pi-worker models lists the exact selectors both accept")
		return exitUsage
	}
	printUsage(a.stderr)
	return exitUsage
}
