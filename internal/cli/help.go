package cli

import (
	"fmt"
	"io"
)

// usage is the one-screen answer to a bad command line.
const usage = `usage: pi-worker version [--json]
       pi-worker models [--timeout <duration>] [--json] [--debug]
       pi-worker doctor [--timeout <duration>] [--json] [--debug]
       pi-worker config show [--json]
       pi-worker config set default-model <provider/model> [--debug] [--timeout <duration>]
       pi-worker config set max-model-workers <n>
       pi-worker skill install [--json]
       pi-worker skill status [--json]
       pi-worker skill receipt-path [--json]
       pi-worker runs list [--json]
       pi-worker runs prune --keep <n> [--yes] [--json]
       pi-worker runs status <id> [--json]
       pi-worker runs wait <id> [--timeout <duration>] [--debug] [--json]
       pi-worker runs cancel <id> [--json]
       pi-worker worktrees list [--json]
       pi-worker worktrees remove <name> [--yes] [--json]
       pi-worker run [--task <prompt> | --task-file <path>]... [--model <provider/model>] [--thinking <level>] [--data <paths>] [--writes <paths>] [--timeout <duration>] [--verify <command>] [--worktree <name>] [--background] [--json] [--debug] [--no-transcript]
Details for one command: pi-worker <command> --help
`

func printUsage(w io.Writer) { fmt.Fprint(w, usage) }

// The detailed help of each command, printed by "pi-worker <command> --help".
// It is the command's offline contract: tests check that it names every flag
// and keeps its lines at 80 bytes.
const (
	runHelp = `pi-worker run - hand tasks to Pi workers and report what they did

Usage:
  pi-worker run [--task <prompt> | --task-file <path>]... [flags]

Each --task or --task-file is one worker; one to three per run, and the two
cannot be mixed. With neither, one task is read from stdin. --model,
--thinking, --writes and --data placed after a task belong to that task.
--model and --thinking placed before every task are the run default;
--writes and --data may precede the task only when there is one task.

Flags:
  --task <prompt>        the task text, inline
  --task-file <path>     the task text, read from a file
  --model <provider/id>  exact selector from ` + "`" + `pi-worker models` + "`" + `; never
                         substituted. Without it the configured default
                         applies (pi-worker config set default-model);
                         with neither, the run is refused (exit 2)
  --thinking <level>     off, minimal, low, medium, high, xhigh or max;
                         omitted: Pi's default for the model
  --writes <paths>       comma-separated workspace-relative paths the task
                         may write, checked after the run. Matches whole
                         path segments: internal/run covers
                         internal/run/x.go, not internal/runner.go. Every
                         task declares or none does; --writes "" declares
                         no writes; declarations must not overlap, and a
                         run may declare at most 10 000 paths in total
  --data <paths>         comma-separated UTF-8 text files appended to the
                         task as material to work on, not instructions.
                         Advisory, not containment: pass nothing the
                         worker should not act on
  --timeout <duration>   execution budget per task, default 30m; time
                         waiting in the queue (up to 15m) is not counted.
                         A worker queues because the whole machine runs at
                         most max-model-workers at once (pi-worker config)
  --verify <command>     one check run in the workspace after every worker
                         completed, with its own budget of the same size.
                         Split on spaces, no shell: | & ; < > $ ` + "`" + ` quotes
                         and backslashes are refused; put more in a script
  --worktree <name>      work in a new checkout at
                         <repo>/.pi-worker/worktrees/<name> on branch
                         run/<name>, made from HEAD. It has committed files
                         only, no node_modules, .env or submodules. The run
                         works in its root, also when you start it in a
                         subdirectory: --writes and --verify are relative
                         to that root. A separate directory, not a sandbox
  --background           return at once with the run id; follow it with
                         pi-worker runs wait <id> --timeout <slice> --json
  --json                 print one JSON document on stdout; do not pipe it
  --debug                lifecycle lines on stderr; send them to a file
                         outside the workspace. With --background they
                         go to a file in the run's state, named on
                         stderr; runs wait <id> --debug streams them
  --no-transcript        keep no copy of each worker's Pi session. By
                         default it stays in the run's directory as
                         worker-<n>/, named by transcript, until runs
                         prune: prompt, tool output and files read,
                         secrets included. Never paste it into a report

Every run is carried out by a supervisor process. Without --background,
run starts it, prints "pi-worker: run <id>" on stderr once it is accepted,
and waits for it. Ctrl-C cancels the run and still waits for it (exit 8).
If this command is killed, the run keeps going until its --timeout;
runs list or that id finds it, and runs wait <id> follows it.

Result (--json): read root outcome first. Report each worker's model,
thinkingLevel, status, explanation (or partialExplanation when there is
none), error, warning and transcript (its path only), and the root fields
changes, writes, verification, git, leftoverProcesses and worktree (its
path and branch, present only with --worktree). A failed run's changes
still lists what was written; nothing is rolled back. A completed run can
still carry changes.omitted (the changes could not be measured) and
writes.skipped (--writes was not checked): say so. In changes, dirtyBefore
marks a path that was already dirty before the run: its counts include that
earlier work, and an untracked file the run only edited is still listed
with status added. A dirtyBefore entry with zero counts can mean the run
put the path back to its committed content, so that earlier work is gone:
read the path before you report it.

Outcome and exit code:
  0  completed            the only success; still read the deliverable
  2  (refused)            fix the arguments and run again
  3  workers-unavailable  Pi or the model was not ready: a setup problem
  4  undeclared-writes    a write outside its task's --writes was found
  5  task-failed, partial a worker failed; a provider refusal such as 403
                          in its error is an access problem, not the task
  6  verification-failed  --verify failed; read verification
  7  timeout              read partialExplanation, warning and changes;
                          with no document, report the interruption
  8  cancelled            and stop
  9  internal-error       an internal failure, or the answers were too big
                          to store and were dropped

Workers run bash with your permissions in this workspace; this is not a
sandbox. Say in the task which git operations are allowed.

Full contract: https://github.com/arasovic/pi-worker/blob/main/docs/usage.md
`

	runsHelp = `pi-worker runs - list, follow and clean up runs

Usage:
  pi-worker runs list [--json]
  pi-worker runs status <id> [--json]
  pi-worker runs wait <id> [--timeout <duration>] [--debug] [--json]
  pi-worker runs cancel <id> [--json]
  pi-worker runs prune --keep <n> [--yes] [--json]

list    every run on this machine, newest first, foreground and background,
        with its outcome: the run's own, error (the finish line carried
        no result), running, interrupted (its owner is gone) or unknown
        (its record cannot be read)
status  one background run's latest state, at once; waits for nothing
wait    reads a background run until it finishes, then prints what run
        prints for it; it never cancels the run. --timeout bounds the wait,
        default 30m. When it runs out, the latest state is printed, the exit
        is 7 and the run keeps going: wait again or ask status later.
        --debug streams the lifecycle lines of a run started with --debug
        to stderr
cancel  asks a background run to stop and returns at once; follow it with
        wait to see it end as cancelled
prune   deletes runs, keeping the newest <n>: a run's directory and its
        record go together. A running run is never deleted, and neither
        is an unreadable one changed in the last hour. A pruned run is
        gone: status and wait no longer know it, so collect its result
        first. It asks first; --yes skips the question and is required
        with --json or without a terminal

A finished background run exits with the code the same run would have in the
foreground: see pi-worker run --help. status of a run still going exits 0.
Otherwise: 0 done or declined; 2 bad arguments, an unknown run id, or prune
refused; 9 the records or the background store cannot be read, a delete
failed, or status, wait or cancel found no live supervisor.
`

	worktreesHelp = `pi-worker worktrees - list and remove the checkouts run --worktree made

Usage:
  pi-worker worktrees list [--json]
  pi-worker worktrees remove <name> [--yes] [--json]

A managed worktree is <repo>/.pi-worker/worktrees/<name> on branch
run/<name>; nothing else is managed.

list    name, path, branch, dirty (it has uncommitted changes) and merged
        (its branch is in your current HEAD); changes nothing. A worktree
        that is broken or still being made is named on stderr instead
remove  deletes one clean, merged worktree, then its branch. There is no
        force: merge or discard the work first. It refuses the worktree
        you are in, one that a run is still running in, and one with a
        submodule whose changes or commits are nowhere else. Files that git
        ignores, such as build output, dependencies and local environment
        files, are deleted with it. It asks first; --yes skips only the
        question and is required with --json or without a terminal

Exit: 0 done or declined; 2 bad arguments, not found, broken, in use, dirty,
not merged or work only in a submodule; 9 git failed, the run records cannot
be read, or the worktree changed after you confirmed: retry.
`

	modelsHelp = `pi-worker models - list the model selectors Pi reports

Usage:
  pi-worker models [--timeout <duration>] [--json] [--debug]

Asks Pi once for its model catalog; no model is started and no prompt is
sent. Pass one printed provider/id selector to run --model, exactly.

A listed model is not proof of access. A model the account has lost still
appears here, and doctor does not catch it either. The refusal shows up only
when a run sends its prompt: the worker fails with the provider's error (for
example 403) and the run ends task-failed, exit 5. That is a setup problem,
not a task problem.

Flags:
  --timeout <duration>  budget for the query, default 30s
  --json                one document: models, each with provider, id and
                        selector
  --debug               lifecycle lines on stderr

Exit: 0 listed; 2 bad arguments; 3 Pi is missing or unavailable, or the
catalog is empty; 7 timeout; 8 cancelled; 9 Pi answered with malformed data.
`

	doctorHelp = `pi-worker doctor - check that this machine is ready to run workers

Usage:
  pi-worker doctor [--timeout <duration>] [--json] [--debug]

Inspects only: it never repairs, logs in, switches models or sends a prompt.
Checks, in order: pi-executable, pi-version, config, model-catalog,
default-model, workspace. A warning leaves the machine ready; a failed check
makes it not ready. The workspace check only warns: outside a git work tree
a run still works, but cannot report what it changed. doctor does not prove
access to a model; see pi-worker models --help.

Flags:
  --timeout <duration>  budget for the inspection, default 30s
  --json                one result document; nothing on stdout when the
                        inspection times out, is cancelled or aborts
  --debug               lifecycle lines on stderr

Exit: 0 ready, warnings allowed; 2 bad arguments; 3 not ready; 7 timeout;
8 cancelled; 9 internal failure.
`

	configHelp = `pi-worker config - show or set the personal defaults

Usage:
  pi-worker config show [--json]
  pi-worker config set default-model <provider/model> [--debug]
      [--timeout <duration>]
  pi-worker config set max-model-workers <n>

show               reads the local file only and never starts Pi; a
                   missing file is the empty default
default-model      the model a run uses when neither the task nor the run
                   names one. Pi's catalog is asked once, and the selector
                   is saved only when it is listed exactly; nothing is
                   substituted. --timeout bounds that query, default 30s
max-model-workers  how many workers may run at once across this machine,
                   default 3; saved locally, Pi is not contacted. There is
                   no per-run override

Exit: 0 done; 2 bad arguments; 3 Pi is missing or unavailable, or the
selector is not in the catalog; 7 timeout; 8 cancelled; 9 the configuration
cannot be read or written, a read through a dangling config.json link, or
a write through any config.json link.
`

	skillHelp = `pi-worker skill - install the agent skill and report on it

Usage:
  pi-worker skill install [--json]
  pi-worker skill status [--json]
  pi-worker skill receipt-path [--json]

install       installs or updates the skill of this pi-worker for every
              coding agent it finds, then prints what status prints. It
              needs no network and replaces only a skill that pi-worker
              installed and nobody changed. npm up to version 11 does the
              same when it installs pi-worker, npm 12 only when you have
              allowed its install script
status        read-only: checks the installer's receipt against the files
              on disk and names a recovery command when they disagree.
              stale means the files are intact but an older release
              installed them; install updates them
receipt-path  prints where that receipt is stored

Exit: 0 verified; 2 bad arguments; 3 missing, drifted, stale or incomplete;
8 cancelled; 9 the receipt cannot be read.
`

	versionHelp = `pi-worker version - print which build this is

Usage:
  pi-worker version [--json]
  pi-worker --version [--json]

--json prints one document with version, commit and buildDate. A source
build reports dev, unknown and unknown.
`
)
