package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/arasovic/pi-worker/internal/runlog"
	"github.com/arasovic/pi-worker/internal/worktree"
)

// worktreesSchemaVersion versions the documents of "worktrees".
const worktreesSchemaVersion = 1

type worktreesOptions struct {
	command string
	name    string
	format  outputFormat
	yes     bool
}

type worktreeListEntry struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Branch string `json:"branch"`
	Dirty  bool   `json:"dirty"`
	Merged bool   `json:"merged"`
}

type removedWorktree struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Branch string `json:"branch"`
}

func (a *app) parseWorktrees(args []string) (action, error) {
	opts, err := parseWorktreesArgs(args)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) int {
		if opts.command == "remove" {
			return a.removeWorktree(ctx, opts)
		}
		return a.listWorktrees(ctx, opts.format)
	}, nil
}

// parseWorktreesArgs accepts "list [--json]" and "remove <name>" with --yes and
// --json after the name.
func parseWorktreesArgs(args []string) (worktreesOptions, error) {
	var opts worktreesOptions
	if len(args) == 0 {
		return opts, errors.New("worktrees requires a subcommand")
	}
	opts.command = args[0]
	flags := args[1:]
	switch opts.command {
	case "list":
	case "remove":
		if len(args) < 2 || strings.HasPrefix(args[1], "-") {
			return opts, errors.New("worktrees remove requires a name")
		}
		if !worktree.ValidName(args[1]) {
			return opts, invalidWorktreeNameError(args[1])
		}
		opts.name, flags = args[1], args[2:]
	default:
		return opts, fmt.Errorf("unknown worktrees command %q", args[0])
	}

	s := scanArgs(flags)
	for s.scan() {
		var err error
		switch {
		case s.name == "--json":
			opts.format = jsonOutput
			err = s.boolean()
		case s.name == "--yes" && opts.command == "remove":
			opts.yes = true
			err = s.boolean()
		case s.name == "--yes":
			err = errors.New("flag --yes is not valid with worktrees list")
		default:
			err = s.unexpected()
		}
		if err != nil {
			return opts, err
		}
	}
	return opts, nil
}

// managedWorktrees lists the managed worktrees of the repository around dir,
// the current directory. It returns a non-zero exit code, the reason reported,
// when it cannot.
func (a *app) managedWorktrees(ctx context.Context) (dir string, entries []worktree.Entry, code int) {
	dir, err := os.Getwd()
	if err != nil {
		return "", nil, a.fail("determine workspace: %v", err)
	}
	entries, err = a.env.worktrees(ctx, dir)
	if err != nil {
		return "", nil, a.fail("list worktrees: %v", err)
	}
	return dir, entries, exitOK
}

func (a *app) listWorktrees(ctx context.Context, format outputFormat) int {
	_, entries, code := a.managedWorktrees(ctx)
	if code != exitOK {
		return code
	}
	entries = slices.DeleteFunc(entries, func(entry worktree.Entry) bool {
		if entry.Problem != "" {
			fmt.Fprintf(a.stderr, "pi-worker: worktree %q is not listed: %s\n", entry.Name, entry.Problem)
		}
		return entry.Problem != ""
	})
	if format == jsonOutput {
		listed := make([]worktreeListEntry, 0, len(entries))
		for _, entry := range entries {
			listed = append(listed, worktreeListEntry{entry.Name, entry.Path, entry.Branch, entry.Dirty, entry.Merged})
		}
		return a.printJSON("worktrees", struct {
			SchemaVersion int                 `json:"schemaVersion"`
			Worktrees     []worktreeListEntry `json:"worktrees"`
		}{worktreesSchemaVersion, listed})
	}
	if len(entries) == 0 {
		fmt.Fprintln(a.stdout, "no managed worktrees")
		return exitOK
	}
	printWorktreeTable(a.stdout, entries)
	return exitOK
}

func (a *app) removeWorktree(ctx context.Context, opts worktreesOptions) int {
	if !opts.yes && (opts.format == jsonOutput || !a.env.isTerminal()) {
		fmt.Fprintln(a.stderr, "pi-worker: worktrees remove needs --yes when it cannot ask")
		return exitUsage
	}
	dir, entries, code := a.managedWorktrees(ctx)
	if code != exitOK {
		return code
	}
	i := slices.IndexFunc(entries, func(e worktree.Entry) bool { return e.Name == opts.name })
	if i < 0 {
		fmt.Fprintf(a.stderr, "pi-worker: worktree %q not found\n", opts.name)
		return exitUsage
	}
	selected := entries[i]
	if code := a.checkRemoval(ctx, dir, selected); code != exitOK {
		return code
	}

	if !opts.yes {
		confirmed, err := a.confirmRemoval(ctx, selected)
		if err != nil {
			return a.reportCancelledRemoval()
		}
		if !confirmed {
			fmt.Fprintln(a.stdout, "nothing removed")
			return exitOK
		}
	}
	if ctx.Err() != nil {
		return a.reportCancelledRemoval()
	}
	if err := worktree.Remove(ctx, dir, selected); err != nil {
		return a.fail("%v", err)
	}
	if opts.format == jsonOutput {
		return a.printJSON("worktrees", struct {
			SchemaVersion int             `json:"schemaVersion"`
			Removed       removedWorktree `json:"removed"`
		}{worktreesSchemaVersion, removedWorktree{selected.Name, selected.Path, selected.Branch}})
	}
	fmt.Fprintf(a.stdout, "removed worktree %q on branch %q\n", selected.Name, selected.Branch)
	return exitOK
}

// checkRemoval returns a non-zero exit code, the reason reported, when entry
// must stay. The worktree of a run that has just begun looks like a finished
// one, clean and merged, so the run records have to tell.
func (a *app) checkRemoval(ctx context.Context, dir string, entry worktree.Entry) int {
	runs, code := a.listedRuns()
	if code != exitOK {
		return code
	}
	for _, run := range runs {
		if run.Outcome == runlog.OutcomeRunning && entry.Holds(run.Workspace) {
			entry.Problem = fmt.Sprintf("run %s is still running in it", run.RunID)
		}
	}
	// An error here can be about a submodule that is not even checked out. The
	// removal finds out whether it matters.
	if submodule, _ := worktree.SubmoduleAtRisk(ctx, entry.Path); submodule != "" && entry.Problem == "" {
		entry.Problem = fmt.Sprintf("submodule %q has changes or commits that are nowhere else", submodule)
	}
	if err := worktree.ValidateRemove(dir, entry); err != nil {
		fmt.Fprintf(a.stderr, "pi-worker: %v\n", err)
		return exitUsage
	}
	return exitOK
}

// confirmRemoval shows what a removal deletes and asks.
func (a *app) confirmRemoval(ctx context.Context, entry worktree.Entry) (bool, error) {
	printWorktreeTable(a.stderr, []worktree.Entry{entry})
	fmt.Fprintln(a.stderr, "files git ignores in this checkout (for example build output, dependencies or local environment files) are deleted with it")
	return a.confirm(ctx, fmt.Sprintf("remove worktree %q on branch %q at %q? [y/N] ", entry.Name, entry.Branch, entry.Path))
}

// reportCancelledRemoval exits 9, where other cancelled commands exit 8.
func (a *app) reportCancelledRemoval() int {
	return a.fail("worktrees remove cancelled")
}

func printWorktreeTable(w io.Writer, entries []worktree.Entry) {
	table := tabwriter.NewWriter(w, 0, 4, 4, ' ', 0)
	fmt.Fprintln(table, "NAME\tPATH\tBRANCH\tDIRTY\tMERGED")
	for _, entry := range entries {
		fmt.Fprintf(table, "%s\t%s\t%s\t%t\t%t\n", entry.Name, entry.Path, entry.Branch, entry.Dirty, entry.Merged)
	}
	table.Flush()
}
