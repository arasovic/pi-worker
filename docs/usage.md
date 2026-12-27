# Pi Worker Usage

This documents Pi Worker's public behavior.

## Agent skill

The canonical provider-neutral agent skill is
[`skills/pi-worker`](../skills/pi-worker). Use it when delegating bounded coding
work to Pi workers, such as on cheaper or separately metered models.
It resolves informal model names from the catalog, uses an exact
explicit selector without fallback, and otherwise lets the configured default
apply. It keeps model and explicit reasoning effort separate, falls back to
the nearest available level when a requested one is unsupported, uses
external task files, keeps parallel work disjoint, and returns the parsed
final JSON result without debug or raw protocol output.

## Prerequisites

- Node.js 22.20.0 or newer and npm.
- Installed Pi CLI. Version **1.11.0** is the verified compatibility surface;
  other semantic versions remain usable with an explicit warning.
- Provider authentication is configured in Pi itself. Do not pass credentials/secrets via `pi-worker` argv.
  - Open Pi interactively and use Pi's own authentication flow.
- Optional: git. With version 2.16 or newer a run also reports what it changed.
  `--worktree` needs version 2.17 or newer.

Pi Worker supports macOS and Linux on arm64 and x64 only; those are the
distributed runtime targets. Windows, FreeBSD, OpenBSD, NetBSD, Solaris, and
Plan 9 are not supported: CI only checks that the binary still compiles for
them, and none is runtime-tested or released. Every run is carried out by a
supervisor process that only macOS and Linux can host, so on every other
target `pi-worker run` exits `9` with `pi-worker: run is not supported on this
platform`, and `pi-worker run --background` exits `9` with a start error on
stderr. Native archives for those runtime targets are
published on [GitHub Releases](https://github.com/arasovic/pi-worker/releases).

Install the public package and then the agent skill. Run both commands again to
update:

```sh
npm install -g pi-worker
pi-worker skill install
```

The binary alone can be installed from the public Go module. It contains the
skill too, so `pi-worker skill install` works without npm:

```sh
go install github.com/arasovic/pi-worker/cmd/pi-worker@latest
```

The binary lands in `go env GOBIN`, or in `$(go env GOPATH)/bin` when GOBIN
is unset. That directory must be on PATH for the `pi-worker` command to
resolve. Confirm the location with:

```sh
gobin=$(go env GOBIN)
ls "${gobin:-$(go env GOPATH)/bin}/pi-worker"
command -v pi-worker
```

## Source build

For the current checkout, the repository declares Go 1.26 language compatibility
and a Go 1.26.12 toolchain:

```sh
go build -o ./bin/pi-worker ./cmd/pi-worker
```

After a source build, use `./bin/pi-worker` in place of `pi-worker` for the
commands in this document.

> Source-build metadata defaults to `version=dev`, `commit=unknown`, and
> `build date=unknown`; the human version output is `pi-worker dev`. Release
> artifacts inject all three values and print the full 40-hex commit.

## Skill installation

`pi-worker skill install` installs the skill of the running version for every
coding agent it finds on this machine. It needs no network. The skill goes to
`~/.agents/skills/pi-worker`, where many agents look for skills. An agent that
looks only in a directory of its own gets a link there.

When a variable such as `CLAUDE_CONFIG_DIR` or `HERMES_HOME` moves that directory,
the link goes to the new place. The install does not look for profiles. To give
the skill to a profile of OpenClaw or Hermes, name its directory once. Later
installs leave that link alone.

```sh
OPENCLAW_STATE_DIR=~/.openclaw-work pi-worker skill install
HERMES_HOME=~/.hermes/profiles/work pi-worker skill install
```

Versions up to 1.4.0 also made links for agents that now look in
`~/.agents/skills`, for example `~/.pi/agent/skills/pi-worker`. These links stay.
Only older versions of these agents need them.

The command replaces only what an earlier install left and nobody changed. It
records one of these outcomes in the receipt, and then prints what
`pi-worker skill status` prints:

- `installed`: every agent that was found has the skill of this version. An agent
  with a copy that you made keeps it, and the report lists that copy as an
  external target.
- `blocked`: a place holds a changed skill, or something else with the name
  `pi-worker`. Nothing was installed. The report names each place and what to do
  with it.
- `skipped`: `~/.agents/skills/pi-worker` holds this skill, but it was installed
  in another way, for example as a link to a directory of your own. Nothing was
  installed.
- `failed`: a place could not be written, and stderr names it. The next install
  tries again.

`pi-worker skill status` reports an interrupted install as `failed`, and the next
install completes it. Installs that run at the same time wait for each other.

The npm package also has an install script that runs `skill install`. npm runs
it up to version 11. npm 12 and current versions of pnpm and Bun run it only when
the user has allowed it. Whatever the outcome, the package itself is installed.

npm 11 warns that the install scripts of `pi-worker` are not yet covered by
`allowScripts`, but runs them. To silence that, and to let npm 12 run them on
each update, run `npm config set allow-scripts=pi-worker --location=user`,
keeping any packages you already allow in the comma-separated list.

npm shows the output of the script only with `--foreground-scripts`. Without it,
run `pi-worker skill status` to see the outcome.

With `sudo npm install -g` on macOS, the script starts as root in your home
directory. The install then becomes you, so the skill and the receipt are yours.
Versions up to 1.4.0 stayed root, and after that your commands end with
`permission denied`. This gives the files back to you. Add the `skills` directory
of each other agent that has the skill.

```sh
sudo chown -R "$(id -un)" ~/.agents ~/.claude/skills ~/Library/"Application Support"/pi-worker
```

## Removal

`npm uninstall -g pi-worker` deletes only the program, because npm runs no script
of a package that it removes. Delete the skill and the links to it first.
Otherwise your coding agents go on calling a command that is gone.

```sh
find -H ~/.[a-z]* -maxdepth 4 -type l -path '*/skills/pi-worker' -exec rm {} +
rm -r ~/.agents/skills/pi-worker
npm uninstall -g pi-worker
```

The first command deletes the links of all agents that keep their files in your
home directory. When a variable such as `CLAUDE_CONFIG_DIR` names another place for
an agent, delete the link there too.

Your default model, the queue and the run records stay in
`~/Library/Application Support/pi-worker` on macOS and `~/.config/pi-worker` on
Linux. Worktrees of runs stay in `.pi-worker/worktrees` of their repository. See
[Managed worktrees](#managed-worktrees) for how to remove them.

## Supported commands

- `pi-worker version [--json]`
- `pi-worker models ...`
- `pi-worker doctor [--timeout <duration>] [--json] [--debug]`
- `pi-worker config show [--json]`
- `pi-worker config set default-model <provider/model> [--debug] [--timeout <duration>]`
- `pi-worker config set max-model-workers <n>`
- `pi-worker skill install [--json]`
- `pi-worker skill status [--json]`
- `pi-worker skill receipt-path [--json]`
- `pi-worker runs list [--json]`
- `pi-worker runs prune --keep <n> [--yes] [--json]`
- `pi-worker runs status <id> [--json]`
- `pi-worker runs wait <id> [--timeout <duration>] [--debug] [--json]`
- `pi-worker runs cancel <id> [--json]`
- `pi-worker worktrees list [--json]`
- `pi-worker worktrees remove <name> [--yes] [--json]`
- `pi-worker run ...`
- `pi-worker -h` / `pi-worker --help` print this usage to stdout and exit `0`;
  `pi-worker <command> --help` prints that command's detailed help to stdout
  and exits `0`; every command has one; for a command with subcommands,
  `--help` after the subcommand works too. Any other
  unknown command names itself on stderr before the usage and exits `2`.

## Version

```text
pi-worker version [--json]
```

- Human output identifies the build as `pi-worker <version>` and includes the
  release commit and build date when injected.
- `--json` emits one complete `schemaVersion: 1` document with `version`,
  `commit`, and `buildDate`. Source builds report `dev`, `unknown`, and
  `unknown` explicitly.
- `pi-worker --version` is the same command and accepts the same `--json`.

## Model catalog

```text
pi-worker models [--timeout <duration>] [--json] [--debug]
```

- `models` queries Pi once with `get_available_models`; it never activates a
  model or submits a prompt.
- The catalog lists what Pi reports; it does not prove that the account
  can use a model now. A model the account has lost access to still
  appears, and `doctor` does not catch it either, because neither sends
  a prompt. The refusal arrives only after the worker sends its prompt:
  the worker fails with the provider's error in `error` (for example an
  HTTP `403`), and the run ends `task-failed`, exit `5`. Treat it as a
  setup problem, not a task problem.
- The catalog process enables only `read,grep,find,ls`; it cannot write files
  or run shell commands through Pi.
- Human output is one sorted exact `provider/id` selector per line.
- A selector is split at its first slash. An entry whose provider has a slash
  therefore cannot be named. It is left out, and stderr says how many entries
  were.
- `--json` emits one object with `schemaVersion: 1` and sorted `models`, each
  containing `provider`, `id`, and `selector`.
- The default timeout is `30s`. An empty catalog is a readiness failure (exit
  code `3`), as is a missing or unavailable Pi executable. Malformed Pi data is
  a protocol/internal failure (exit code `9`).

## Local readiness doctor

```text
pi-worker doctor [--timeout <duration>] [--json] [--debug]
```

- `doctor` is inspection-only: it never repairs configuration, logs in,
  switches providers or models, reads Pi profile/auth files, invokes a model,
  or submits a prompt.
- It performs these checks in this exact order: `pi-executable`, `pi-version`,
  `config`, `model-catalog`, `default-model`, and `workspace`.
- The `workspace` check is advisory and never makes the environment unready.
  It asks the same guard a run asks, so `doctor` and `run` cannot disagree
  about the same directory. A warning means the workspace is not inside a
  confirmed git work tree (or its git state could not be fully measured): the
  run still works, but it cannot prove what it changed — its change manifest
  is omitted with the work-tree-unconfirmed reason and its declared-writes
  check is skipped. `git status` in that directory says why the work tree is
  not confirmed. A directory outside a work tree is not a broken
  environment; it is a reduction in what a run can report.
- Pi `1.11.0` is verified and reports `ok`. A different valid semantic version
  reports `warning` and leaves the environment ready. Unreadable or malformed
  version output reports `failed`. A missing configuration is a warning;
  warnings leave the environment ready. A failed check makes it not ready.
- Skill installation status is reported separately by `pi-worker skill status`.
- `model-catalog` sends only `get_available_models`; it does not activate a
  model or send a prompt. An empty catalog is failed.
- The default timeout is `30s`. Human output has one line per ordered check and
  an overall readiness line. For a completed inspection, `--json` writes exactly
  one `doctor.Result` document to stdout. A timed-out, cancelled, or internally
  aborted inspection writes no result to stdout; `--debug` and diagnostics write
  only to stderr. An unexpected internal failure (exit code `9`) prints the fixed
  line ``pi-worker: the model catalog could not be inspected; run
  `pi-worker models` for the detailed error`` when the model catalog is the
  failed area: doctor never echoes the underlying error text, and `models` is
  the command that reports it. stdout/JSON stays empty on that path.
- Exit codes are `0` for ready or warning-only results, `3` for readiness
  failures, `7` for timeout, `8` for cancellation, and `9` for protocol or
  internal failures. Invalid flags return `2` before an inspection starts.

## Skill installation status

```text
pi-worker skill install [--json]
pi-worker skill receipt-path [--json]
pi-worker skill status [--json]
```

- `skill install` installs or updates the skill, as described in
  [Skill installation](#skill-installation). Then it prints the report of
  `skill status` and exits with its code. When nothing was installed, stderr
  says why. A failed install exits `3` also when the report is `verified`.
- `skill receipt-path` reports the absolute path where the installer receipt is
  stored.
- `skill status` reads and verifies that receipt, including managed/affected
  target status and recovery instructions. It also looks for skills that the
  receipt does not name, in the global skill directories of all known coding
  agents. It is read-only: it never installs, repairs, removes, or adopts a
  skill.
- `--json` emits one complete `schemaVersion: 1` document with `status`,
  `receiptPath`, `installerVersion` (the version recorded when the install
  ran), `programVersion` (the version of the binary producing the document),
  verified and receipt-tracked targets, affected targets, recovery
  instructions, and `externalInspection`. Both version fields are reported
  without a leading `v`, so a release tag and the version it records look
  alike.
- `status` is `stale` when every managed file still matches the receipt but
  the receipt's `installerVersion` differs from the running program's
  `programVersion`, with a single leading `v` ignored on either side so a
  release tag (`v0.7.0`) and the version it records (`0.7.0`) compare as the
  same: the skill on disk is the one the older installer shipped, while the
  program running now ships a newer skill. The document carries both
  versions, and `recovery` names `pi-worker skill install`. A source
  build reports `programVersion` `dev` and never reports `stale`, because a
  dev build does not name a release it could compare against.
- `externalInspection.state` is always `performed` or `unavailable`, and
  `targets` is always an array. It is `performed` only when every global
  target was resolved and inspected. Any partial failure discards all external
  findings, and stderr says why. Missing paths are successful absence.
- External findings are informational and never change the receipt-derived
  exit code. Known identity markers are externally managed and may be stale;
  unknown or absent markers require manual inspection.
- `skill install` never overwrites a changed skill, one that was installed in
  another way, or anything else. To replace such a skill, move each path that the
  report names to another directory, or delete it. Then run
  `pi-worker skill install` again.
- Exit code `0` means the inspection reports `verified`. Missing receipts,
  missing or drifted targets, blocked, skipped, and failed completions, and
  `stale` reports exit `3`.
- A missing receipt file reports `status: "missing"` and exits `3` with a complete JSON document.
- Malformed or unreadable receipts return code `9`.
- A cancelled command exits `8`.
- Usage, cancellation, and internal failures emit no `stdout` document.

## Run records

```text
pi-worker runs list [--json]
pi-worker runs prune --keep <n> [--yes] [--json]
```

- Every run keeps its own directory `<id>/` in the records directory —
  the `runs` directory inside pi-worker's user configuration directory
  (the operating system's user configuration directory plus
  `pi-worker/runs`, the location `runlog.Dir()` resolves). It holds
  `snapshot.json` (the run's state, which `runs status` and `runs wait`
  read), `record.jsonl` (the run record), `owner.lock` (held by the
  run's supervisor for as long as it lives), `debug.log` for a
  `--debug` run, and one `worker-<n>/` directory per worker holding its
  Pi session transcript unless the run was started with
  `--no-transcript` (see `### Worker transcripts`). The run record has
  one line per event: the start line
  written before any worker starts, one line per started worker, one
  line per descendant process of a worker found while the run is alive,
  and the finish line when the run completes. Older versions wrote the
  record as a flat `<id>.jsonl` file in the records directory and kept
  the snapshot in `<id>/` under pi-worker's background directory; those
  runs are still read there. Only run directories and `*.jsonl` files
  in the records directory are records; `reported.json`, its `.tmp-*`
  stages, and any other entry are not.
- `runs list` is read-only: it prints one line per record, newest
  first, and writes nothing — no marker, no watermark, no
  interrupted-run warning. Every run directory is read from its
  `snapshot.json` — those in the records directory and those older
  versions kept under the background directory — and merged with the
  older `.jsonl` records, sorted newest first. A run directory is listed
  instead of a `.jsonl` record with the same run id, and a run directory
  in the records directory instead of an older one, because the
  snapshot is the state `runs status` and `runs wait` read. A run
  directory's `path` is that directory; its outcome is the run's own outcome once finished,
  `running` while its owner lock (`owner.lock` in the run directory) is
  held — for an older run without one, while its supervisor is still
  alive — `interrupted` when the owner is gone before the run finished,
  and `unknown` when its state cannot be read.
- A record's outcome is one of: the run's own outcome, verbatim, when
  its finish line carried a result; `error` when the finish line
  carried the error arm instead; `running` when there is no finish
  line and the start line's process is still alive (a liveness error
  counts as alive); `interrupted` when there is no finish line and
  that process is gone; `unknown` when the record has no usable start
  line at all.
- `runs prune --keep <n>` keeps the newest `n` runs in that command's
  final selection and deletes the rest — one run at a time, stale
  `unknown` runs included — and never deletes a run that is still
  running, whatever its age. `--keep 0` keeps none by age; running
  runs are still spared. It selects from the list `runs list` shows,
  so `--keep` counts runs, not files: a run found in several places —
  a run directory in the records directory, a legacy background run
  directory, a flat `.jsonl` record — is one run, and deleting it
  removes all of them. A run directory is emptied entry by entry,
  never removed as a tree: only `record.jsonl`, `snapshot.json`,
  `debug.log`, `owner.lock`, leftover `.snapshot.json.tmp-*`
  stages, and `worker-<n>/` directories holding only `*.jsonl` files
  (emptied file by file, a symlink is never followed) are removed, and
  a directory holding anything else, at either level, is refused
  whole. Its owner lock is taken before anything in it is removed
  and held until it is gone; a lock someone else holds at that
  moment spares the run as running. A pruned run is gone: `runs
  status` and `runs wait` exit `2` for it as an unknown run, so
  collect a background run's result before pruning it. An `unknown`
  run is deleted like any other, except while its record or run
  directory has changed within the last hour:
  prune cannot tell an unreadable record apart from one being written,
  so a record that changed recently is kept and reported — a later
  prune deletes it once it stops changing. That freshness question is
  asked twice, when the records are chosen and again at the moment
  each one is deleted, because the confirmation question in between
  waits on a person for as long as they take. `--keep` applies only to
  that command's final selection; it is not a lasting minimum for a
  later separate prune. A stale symlink named like a record is deleted
  like any other unreadable record — the link is removed, never
  whatever it points at. Pruned ids are never removed from the
  interrupted-run marker, and the marker itself is never a deletion
  target.
- Without `--yes`, prune lists on stderr the records it is about to
  delete and asks `delete <n> run records? [y/N]`. After an
  affirmative answer, it re-lists immediately before deletion, making
  one fresh selection; if the ordered runs selected for deletion, or
  the places any of them was found, changed, it deletes nothing, exits `9`, and asks the caller to
  retry. Only `y` or `yes` (case-insensitive, after trimming spaces)
  proceeds, and anything else — `n`, an empty line, an EOF — deletes
  nothing, prints `nothing deleted`, and exits `0`. Existing per-file
  identity checks and running/unreadable safety checks still apply.
  With neither `--yes` nor a terminal on stdin, and always with
  `--json` without `--yes`, prune refuses, deletes nothing, and exits
  `2` — the refusal comes before everything, the records directory not
  even resolved first, so it exits `2` even when the directory cannot
  be resolved or read. A Ctrl-C stops the prune, including while the
  confirmation question is on screen: what was already deleted stays
  deleted and is still reported, nothing further is removed, and the
  exit is `9`.
- With `--yes`, prune has no human wait. It lists/selects once
  immediately before deletion, adds no lock beyond each run
  directory's own owner lock, and does not otherwise coordinate
  another prune.
- The human output prints one line per run as it goes — `deleted
  <id>` for a run it removed, `kept <id>` for one it spared at the
  last moment — and then a summary line, `kept <n> newest`, plus one
  clause per spared kind — `, <m> still running` and `, <m>
  unreadable` — each clause appearing only when at least one record
  of that kind was spared. The unreadable clause says only that the
  record could not be read; the two ways a record ends up in
  `keptUnreadable` are listed below.
- At the moment of each delete the name is re-checked against what
  was listed: a record whose name no longer holds the file that was
  listed — a replacement, a freshly written file under the same name,
  or nothing the selection ever captured — is refused, reported on
  stderr, and not counted as deleted, except an `unknown` record
  whose file has changed within the last hour, which is spared before
  the identity check ever runs and is reported as kept even when the
  name now holds a different file; and the same for a record that
  cannot be examined at all. When the name still holds the listed
  file, a regular file or a symlink is removed — the symlink removal
  takes the link, never its target — and anything else under a
  record's name is refused. An `unknown` record whose file has
  changed within the last hour is spared before the identity check,
  as above.
- Both commands emit one `schemaVersion: 1` document with `--json`.
  `runs list --json` carries a `runs` array — empty, never null, when
  there is nothing to list. `runs prune --json` (which requires `--yes`)
  carries `deleted`, the run ids actually deleted, and the two kept
  arrays, `keptRunning` and `keptUnreadable`: a run still running
  lands in the first, a record that could not be read in the second —
  a record ends up there when its file changed within the last hour
  or its timestamp could not be read at all — the split is by what
  is known about the record, each id in its own array, and an
  unreadable record is never reported as running. It also carries
  `keptNewest`, how many records the `--keep` rule kept (capped by
  the records that exist). The three arrays are empty, never null,
  whether nothing was deleted, no running run was spared, or nothing
  unreadable was spared.
- Exit codes: `0` on success — for prune, that includes nothing to
  prune and the user declining; `2` for a usage error or the prune
  refusal; `9` when the records directory cannot be resolved or read,
  when a prune delete fails (a failure is reported on stderr, does
  not stop the other deletions, and the exit is `9`), or when the
  prune is cancelled.
- At the start of every run, `--background` included, pi-worker also
  checks whether an earlier settled run may have left
  processes running, and warns on stderr when
  it finds any: one line per run naming the record's full path and the
  possibly-leftover pids — up to ten, then a count of the rest, inside
  the same parentheses — capped at five runs with one summary line
  naming the records directory for the remainder. The warning appears at
  the start of the next run and is repeated on every run for as long as
  the processes are still running; it only reports, and never kills or
  signals the processes it names. The wording says these are possible
  leftovers associated with an earlier run rather than asserting that
  they are: the scan cannot distinguish every shape it sees (below), so
  the line must not promise an attribution stronger than it can
  support.
- While a run is alive, pi-worker looks up the worker's descendant
  processes about once a second and records each one. A recorded
  descendant that is still alive, with the same process identity, is
  reported even when it left the worker's group. A process that starts
  and loses its link to the worker within about a second can still be
  missed.
- When a run's group has fully emptied, the operating system may hand
  its number to something else. If the new holder leads a process group
  of its own under that number — its process-group id equals its pid —
  the group is the holder's, not the run's, and the warning stays
  silent; if the new holder belongs to some other group — its
  process-group id differs from its pid — it does not lead the recorded
  number's group, and any member still carrying that group number is
  the run's genuine survivor, reported under the same age floor as any
  other.
- A process created after the earlier run finished is not reported, even
  when a surviving process of that run started it: the finish time is the
  cut-off that keeps a reused group number from being blamed on the run.
- A record whose worker line carries no creation time is never
  reported: every record written before that field existed is this
  class, and the identity of the process the number names cannot be
  confirmed, so those old records stay unreportable by design. A worker
  process-table row that cannot be read skips only that worker; the
  other workers of the same run are still scanned.
- At the end of every run, pi-worker also lists processes that this run
  started and that are still running: one stderr warning line in human
  mode, and root `leftoverProcesses` in JSON. It only reports them; it
  never ends, signals, or waits on them. The limits of what it can see
  are in [the run JSON contract](json-contracts.md#run---json).

## Background runs

```text
pi-worker run --background [--json] ...
pi-worker runs status <id> [--json]
pi-worker runs wait <id> [--timeout <duration>] [--debug] [--json]
pi-worker runs cancel <id> [--json]
```

- Every run is a supervised run. `run` without `--background` starts the
  run exactly as `run --background` does — the same pre-run warnings, the
  same checkout, the same supervisor and acceptance handshake — and then
  waits for it in the same command. Once the run is accepted it prints
  `pi-worker: run <runId>` on stderr, once; `run --background` prints no
  such line, since its accepted output already names the run. When the run
  has finished, `run` prints what `runs wait <runId>` prints for it — the
  same human summary, or with `--json` the result document, which is the
  `result` field of the snapshot `runs wait --json` prints — on the same
  streams, and exits with the code of the run's stored outcome.
- A waiting `run` that is killed — `SIGKILL`, or its terminal closed —
  leaves the run going: it finishes by itself, bounded by its `--timeout`
  (default `30m`), and `runs list` or the identity on the
  `pi-worker: run <runId>` line finds it for `runs status` and
  `runs wait`. A Ctrl-C cancels the run instead; see
  `### Ctrl-C / timeout cleanup and lifecycle boundary`.
- A waiting `run` whose supervisor is gone before the run finished prints
  `pi-worker: run <runId>: supervisor is no longer there; the run was
  interrupted and will not finish` on stderr and exits `9`; one that can
  no longer read the run's state prints `pi-worker: load snapshot (<runId>):
  <error>` and exits `9`. Neither prints a document.
- `run --background` accepts the run, hands it to a detached supervisor
  process, and returns as soon as that supervisor has written the
  accepted state durably. The tasks keep going after the command exits.
  The supervisor runs in its own session, so a Ctrl-C or hangup in the
  terminal that started the run does not reach it, and its workers have
  no controlling terminal; `runs cancel` stops the run. Human output is
  one line naming the run identity and the number of
  workers; `--json` prints the accepted run document instead. It leaves out
  each task's prompt, which the caller has just sent; `runs status --json`
  shows it. Exit `0`
  means accepted, not finished: no task has produced a result yet.
- Before the start, every `run` prints its pre-run warnings on stderr in
  this order: the Pi version probe (see `### Model selection`), the
  shared-workspace warning, interrupted earlier runs, and processes an
  earlier run may have left running (see `## Run records`), including
  their `check unavailable` forms. After acceptance come the
  `pi-worker: worktree` line of a `--worktree` run, then, without
  `--background`, the `pi-worker: run <runId>` line. The two earlier-run
  scans read the run records — both the `<id>.jsonl` files and the run
  directories `<id>/` in the records directory. Only the interrupted-run
  scan reads and writes the once-only marker, so an interrupted run
  reported by one start is not reported again by the next; the
  leftover-process scan reports again on every run while the processes
  live. A run directory is judged by its `snapshot.json` and its owner
  lock, and an interrupted one is named by the directory's path.
- Every run writes a run record into its run directory: its
  supervisor writes the start line before any worker starts, a worker
  line per started worker, a descendant line per descendant process, and
  the finish line after the terminal state, carrying the same result
  document. A supervisor killed without warning frees its owner lock, so
  the next run reports the run as interrupted, and a settled run's
  leftover processes are reported by the next run's start. When the
  records directory cannot be resolved, the start is refused with exit
  `9` before any worker starts. A record the supervisor cannot write never fails the
  run and is not reported: the supervisor has no terminal to report to.
- The records directory has to be on a file system that keeps file locks,
  because a lock tells a live run from a dead one. A start elsewhere is refused
  with exit `9`. Directories that Docker Desktop on macOS shares with a container
  do not keep them. Set `XDG_CONFIG_HOME` to a directory of the container there.
- A run holds 1 MiB of disk space back for its result, in the file
  `.snapshot.json.tmp-reserve` of its run directory. So the result is stored even
  when the workers have filled the disk. A larger result then loses the workers'
  answers, like one above the 32 MiB ceiling. A start without that space is
  refused with exit `9`.
- A start that was refused exits non-zero without leaving a run behind,
  with or without `--background`, and prints no document:
  `2` when the workspace or the requested private checkout is refused, a path
  or the `--verify` command is not valid UTF-8, or
  the start request is too large (see `### Carried material`),
  `7` when the acceptance handshake ran out of time, `8` when the start
  was cancelled, and `9` for any other internal failure. The handshake
  waits at most 2 minutes for the supervisor to accept the run. A
  `--worktree` start that was refused or cancelled also removes the checkout
  and the branch that it had made.
- `runs status <id>` reads that run's latest durable state exactly once
  and returns. It waits for nothing, so a run in flight is answered
  immediately, and asking again reports whatever has become durable
  since.
- Without `--json`, `runs status` and `runs cancel` print one aligned
  summary table, and so does `runs wait` when the wait ran out or the
  supervisor is gone: a run row, one row per worker with its state, model,
  and answer, plus, for a finished run, the verification, git, change,
  write-check, and leftover-process lines `run` prints (see
  `### Output`) and `outcome=`. No task prompt appears in that table.
  A running worker that has reported Pi activity shows it in the answer
  column as `active <lastEventAt>, <toolCalls> tool calls`, followed by
  `, last <lastTool>` once a tool has started; the times use the table's
  RFC3339 UTC form. A worker with no activity yet leaves that column empty.
  Below the table, each worker with a result may add lines: `worker <id>
  warning: <warning>` for a warning, and, when the answer column shows the
  worker's error rather than its wrap-up report, `worker <id> report: <text>`
  with the report folded to one line and cut to its first 160 characters,
  ending in `…` when cut. When any report was cut, one `full text: pi-worker
  runs status <runId> --json` line follows and points at the machine document
  that carries the full text; the block is separated from the table by one
  empty line, and nothing is added for a run whose workers have no such lines.
  The check lines come after that block, before `outcome=`.
- `runs wait <id>` reads the same state repeatedly until the run
  finishes, then prints the finished run. Without `--json` it prints what
  `run` prints for it — the worker lines, the check
  lines, and `outcome=`, on the same streams (see `### Output`) — and no
  table. A finished run whose snapshot carries no result document is
  printed as the table instead. Waiting is reading and nothing
  else: it never cancels, kills, or attaches to the run.
- A finished run that ended with a run-level error — for example a
  `--verify` command that could not start — makes `runs wait`,
  `runs status`, and `runs cancel` print `pi-worker: <error>` on stderr
  before the result,
  the same line `run` prints, with or without `--json`; the
  `--json` document also carries it as `error`.
- `runs wait --timeout <duration>` bounds the wait. Without one the
  bound is `30m`. When the bound arrives first, the command prints the
  latest state on stdout, says on stderr that the wait ran out, exits
  `7`, and leaves the run alone — the run keeps going and finishes by
  itself, and a later `runs status` reports its result. `runs status`
  takes no `--timeout`: it waits for nothing. A run whose supervisor is
  gone before it finished makes `runs status` and `runs wait` print the
  latest state, say so on stderr, and exit `9`; `runs wait` returns
  at once instead of waiting out the bound.
- `run --background --debug` writes the debug stream (see
  `### --debug debug stream`) to `debug.log` in the run's state directory
  instead of stderr, and prints `pi-worker: debug log <path>` on stderr once
  the run is accepted, in human and `--json` mode alike; stdout is
  unchanged. Each worker appends its own lines as it starts, so the file
  does not exist before the first worker has, and it is created with mode
  `0600`. A worker that cannot open it runs without debug lines and says so
  in its warning: `debug log unavailable: <reason>`. `runs wait <id> --debug` copies the lines already in that file and
  every line added while it waits to stderr, whole lines only, and copies
  the rest once the run has finished, before it prints the finished run.
  Without `--debug`, `runs wait` prints no debug line. A run started without
  `--debug` has no such file, and `runs wait --debug` then prints no debug
  line either.
- `runs cancel <id>` reads and prints the latest state once, and, when the
  supervisor identity still matches the live process, requests a stop with
  `SIGTERM` and returns without waiting or writing a snapshot. The supervisor
  then finishes the run as `cancelled` through the same cleanup path a Ctrl-C
  takes, with the same limits described under
  `### Ctrl-C / timeout cleanup and lifecycle boundary`; use `runs wait` to
  follow it. A stale or unavailable supervisor is not signalled and exits `9`
  because this command never finishes a record on its behalf. The identity
  check and the signal are two steps: a supervisor that exits in between, and
  whose pid is reused in that instant, would receive nothing while the new
  holder of the pid receives the SIGTERM; the window is narrow but not closed.
- Exit codes: a run that has finished exits with the code `run` exits
  with for it — the snapshot carries the run's own
  `outcome` and it goes through the one mapping under `### Exit codes`. A
  `runs status` of a run still going exits `0`: it asked one question
  and answered it. A run whose supervisor is gone before it finished
  makes `runs status` and `runs wait` print the latest state, say so on
  stderr, and exit `9`. A run directory that exists but holds no snapshot
  exits `9` with nothing on stdout. An identity no run is recorded under,
  or one that cannot be a run identity at all, is a usage error and exits
  `2` with nothing on stdout.
- Both commands are refused where no background run can exist — a
  platform whose supervisor process cannot start — with exit `9` and no
  document on stdout.

## Managed worktrees

```text
pi-worker worktrees list [--json]
pi-worker worktrees remove <name> [--yes] [--json]
```

- Only the exact Git-registered pair at
  `<repo-root>/.pi-worker/worktrees/<valid-name>` on branch
  `run/<same-name>` is managed, where `<valid-name>` is 1 to 64
  characters of lowercase letters, digits and hyphens, starting and
  ending with a letter or digit. A checkout elsewhere, a branch without
  its matching directory, or a name outside that form is not a managed
  pair.

- `worktrees list` is read-only, sorted by `name` ascending, and never
  mutates repository state. Each entry reports `name`, absolute `path`,
  `branch` (`run/<name>`), `dirty` (true when the checkout has
  uncommitted changes), and `merged` (true when the branch is merged
  into the caller’s current `HEAD`, not a branch named `main`). Human
  mode prints a table with the columns `NAME`, `PATH`, `BRANCH`, `DIRTY`
  and `MERGED`, or `no managed worktrees` when none exist. `--json` emits one
  `schemaVersion: 1` document with a `worktrees` array (empty, never
  null). See [`docs/json-contracts.md`](./json-contracts.md) for the
  detailed JSON shape.

- Each worktree is judged by itself. When git is still making one, cannot
  find its directory, or has another branch checked out there,
  `worktrees list` leaves it out and names it on stderr with the reason.
  `worktrees remove` refuses that worktree. The others are not affected.

- `worktrees remove <name>` accepts only a clean checkout whose exact
  branch is merged into the caller’s current `HEAD`. A dirty checkout or
  an unmerged branch is refused. No force option exists. "Clean" follows
  git status: files git ignores do not make a checkout dirty and are
  deleted with it — build output, dependencies, or local environment
  files. Copy out anything ignored you want to keep before removing.
  `git status` does not show a change in a file that the index marks
  `skip-worktree` or `assume-unchanged` either, so it is deleted too.

- A worktree that is in use is refused as well. That is the one that the
  current directory is in, and one that a run is still running in. A run that
  waits in the queue counts too. `worktrees list` shows the worktree of a run
  that has just begun as clean and merged. `runs wait <id>` returns when the run
  is over, also after `runs cancel <id>`, which does not wait.

- The repository of a submodule is deleted with the checkout that it is in. So a
  worktree is also refused when one of its submodules has a change, or a commit
  that was never pushed and has no tag. Push the commit, or delete the checkout
  yourself with `git worktree remove --force <path>` and then its branch with
  `git branch -d run/<name>`. A submodule that the run has removed again is not
  examined. Neither is a commit that only the reflog of a submodule still names.

- Confirmation: human mode shows the selected row as a table on stderr
  and asks `remove worktree "<name>" on branch "<branch>" at
  "<path>"? [y/N] ` on stderr. Only `y` or `yes` (case-insensitive,
  after trimming spaces) proceeds; anything else — `n`, an empty line, or
  EOF — prints `nothing removed` to stdout and exits `0` with nothing
  deleted. `--yes` skips only the question; it does not skip clean/merged
  checks. JSON mode and any nonterminal stdin require `--yes` and
  otherwise refuse with exit `2` before inventory.

- After an interactive `yes`, the exact pair and its clean/merged state
  are checked again by a fresh inventory immediately before mutation; if
  the `name`, `path`, `branch`, `dirty`, or `merged` state changed or the
  entry disappeared, nothing is removed, the command exits `9`, and the
  caller is asked to retry.

- On success the checkout is removed with `git worktree remove`, then its
  exact branch. git wants `--force` for a checkout with submodules. It gets it
  only after the checkout and its submodules have passed the checks again. The
  branch is deleted only if it is still merged into the caller’s current `HEAD`,
  also when it has commits that its upstream lacks.
  Human mode prints `removed worktree "<name>" on branch "<branch>"`
  to stdout. `--json` (which requires `--yes`) emits one
  `schemaVersion: 1` document with `removed: { name, path, branch }`. See
  [`docs/json-contracts.md`](./json-contracts.md) for the detailed JSON
  shape. Successful removal still removes the checkout first and then its
  exact branch.

- A Ctrl-C stops the command only until the removal begins. After that the
  removal runs to its end.

- When a file cannot be deleted, for example one that a container made as root,
  the worktree and its branch are gone all the same. The error names the file,
  and the command exits `9`. Delete the rest of the directory yourself.

- If branch deletion fails after checkout removal, the command makes one
  bounded non-force attempt to restore that exact checkout from the
  still-existing branch and still exits `9` without success output. Files that
  git ignored in the old checkout and its submodules do not come back. If
  restoration also fails, the error reports both failures and the branch remains
  available for manual recovery.
  `worktrees remove --json` emits no success document on either failure
  path.

- Exit codes: `0` on success (including a declined confirmation or an empty list), `2` for usage or refusal (invalid name, not found, broken or unfinished, in use, dirty, not merged, work in a submodule that is nowhere else, or missing `--yes` when required), `9` for inventory or mutation failures, for run records that cannot be read, and for the post-confirmation retry case.

## Exact run command

```text
pi-worker run [--task <prompt> | --task-file <path>]... [--model <provider/model>] [--thinking <level>] [--data <paths>] [--writes <paths>] [--timeout <duration>] [--verify <command>] [--worktree <name>] [--background] [--json] [--debug] [--no-transcript]
```

## Personal default model

`pi-worker` stores a versioned JSON configuration document in the operating
system's user configuration directory. Schema 2 (the current schema) carries
three keys: `schemaVersion` (integer `2`), `defaultModel` (an optional
provider/model selector, empty string when unset), and `maxModelWorkers`
(positive integer, effective default `3`). Schema-1 files containing only
their historical fields (`schemaVersion` and `defaultModel`) are accepted and
migrated in memory to schema 2 with `maxModelWorkers: 3`; Load does not
rewrite them on disk.

```text
pi-worker config show [--json]
pi-worker config set default-model <provider/model> [--debug] [--timeout <duration>]
pi-worker config set max-model-workers <n>
```

Replace the provider/model placeholder with one exact selector printed by
`pi-worker models` before running `config set default-model`.

- `config show` reads the local document only. It never launches Pi. A missing
  configuration is an empty default and exits `0`; an invalid configuration
  exits `9`.
- `config show`, `run`, and `doctor` all read through the same `Load`: a
  missing configuration is the empty default everywhere, while a dangling link
  — a `config.json` that is a symlink whose target does not exist — is an
  error everywhere. The load answers not-exist only when the final entry is
  truly absent; when that entry is a link to a missing target it fails with a
  clear dangling-link error instead, so a missing file keeps its meaning while
  a broken link is never read as an empty configuration. The link itself is
  left untouched, and reads through a link whose target exists keep resolving
  as before.
- `config set default-model` requires an exact `provider/model` selector,
  queries Pi's model catalog once, and writes the default only when that
  exact selector is available. It updates only `defaultModel` and preserves
  the current `maxModelWorkers`. A missing or unavailable Pi executable is a
  readiness failure (exit code `3`); protocol/internal failures use exit
  code `9`. There is no fallback.
- `config set max-model-workers <n>` accepts a positive integer, updates only
  `maxModelWorkers`, and preserves `defaultModel`. It never queries the model
  catalog and never contacts Pi. The setter is a local-only write.
- `maxModelWorkers` is enforced machine-wide across runs through a
  file-backed admission gate. The effective default is 3, overridable only through
  `pi-worker config set max-model-workers <n>`. There is no run-level override,
  no daemon, no environment variable, and no priority mechanism.
- Configuration writes use a same-directory temporary file, file sync, atomic
  replacement, and owner-only permissions where supported.
- When the configuration path itself is a symbolic link, `config set` refuses
  before anything is touched: it never replaces or writes through the link it
  inspected, prints the reason to stderr, exits `9`, and leaves the link and
  its target exactly as they were. A dangling link — one whose target does not
  exist — is refused the same way, and its target is never created. Only the
  final `config.json` component is checked: a symlinked parent directory is
  not a refusal, and the write lands in the directory the parent link names.
  Reads still resolve the link: `config show`, `run`, and `doctor` report the
  document the link points at — except that a link whose target is missing is
  reported as the dangling-link error, never as a missing configuration.
- The refusal is one check at one instant, not a lock: another process can
  replace the path after the guard has passed it, and the save then replaces
  whatever holds the name — a swapped-in link included — because the write is
  an atomic rename over the destination, never a follow into a target. The
  guarantee is that a final component observed as a symlink is refused before
  anything is touched and that a save can replace a link but never write
  through one.
- Model precedence is a task's own `--model`, then the run-level
  `--model`, then the configured `defaultModel`, then a usage error
  (exit `2`). When no model resolves, stdin is not read.

## Behavior

### Admission

Every task of every run joins one file-backed machine-wide FIFO before Pi
starts; the run's supervisor process enqueues the tickets and holds the
leases, with or without `--background`. There is no daemon, no priority, no
preemption, no run-level flag, and no environment variable to bypass
admission.

All task tickets for one run are durably enqueued in request order before the
supervisor accepts the run and before any task waits for a lease, so a
multi-task run cannot jump an older ticket. The `runId` recorded in each
admission ticket is the same identifier written to the run record.

Each task's queue budget is fixed at 15 minutes from the time the run is
accepted. Queue time is measured independently of `--timeout` and does not
consume any execution budget.

`--timeout` (default 30m) is the per-task execution budget starting after that
task receives an admission lease. An admitted successful run's optional
verification command gets its own same-sized budget when verification starts.
Worktree setup, the version preflight, and the acceptance handshake are outside
this execution clock; a Ctrl-C during them cancels the start.

Cancelling the run — a Ctrl-C to the waiting `run`, or `runs cancel` — removes
every queued ticket and cancels running workers.
A task keeps its lease until its worker has ended. A ticket that cannot leave
the queue at once, for example on a full disk, leaves it as soon as the queue
can be saved, and the task keeps its result. A ticket whose supervisor is gone
is removed automatically. The owner lock of the run tells whether the supervisor
is there.

If at least one task completes and a sibling times out while still
queued, the run outcome is `partial` and the completed sibling results
are retained. If no task completes and every task times out in the
queue, the run outcome is `timeout`. Each timed-out ticket is removed
from the gate.

`maxModelWorkers` (effective default 3, overridable through config only) limits
the number of concurrent leased tasks across all runs on the same machine. A run
keeps the limit that was set when it started. So a raised limit does not help a
run that waits already, nor the runs behind it. The admission gate lives inside
Pi Worker's user configuration directory and is shared across all processes that
resolve the same config root; two runs from distinct configuration files do not
share a gate.

### Model selection

- Before starting workers, `run` probes `pi --version` once for the whole run;
  `run --background` probes before the start.
  An unverified, unreadable, timed-out, or otherwise failed probe writes one
  bounded warning to stderr and execution continues. It never changes JSON
  stdout or creates a new exit path; the RPC lifecycle still validates the
  effective model and thinking state fail-closed.

- `--model` must be an exact `provider/model` string from the catalog. A
  name the catalog offers is accepted whatever the id contains — an id may
  carry its own upstream slash, a colon, or anything else a routing provider
  reports — and a name the catalog does not offer is refused by the
  catalog-membership check.
- A task's own `--model` wins over the run-level one, and an explicit
  `--model` at either level always wins over the configured default.
  `--model` never rewrites the configuration document. The configured default
  counts only for a task that no `--model` covers. The document itself is read
  for every run, because it holds `maxModelWorkers`. An invalid one ends the
  command with exit code `9`, also when every task names its own model.
- `run` resolves the model by:
  1. `get_available_models`
  2. exact catalog match
  3. `set_model`
  4. confirmation check that `set_model` returns the exact same `provider` and `id`
- If no exact model match exists, or confirmation differs/missing, execution stops with an error. There is **no** pattern matching, fallback, or switching.
- Each worker gets at most three startup/handshake attempts before the prompt. Every attempt launches a fresh process and reruns the pre-prompt checks; the task prompt itself is sent once only, never retried. If a later attempt succeeds after a retryable startup failure, the worker result carries a warning naming the successful retry, and the run record stores each started process through the existing worker-identity line.
- After a turn settles without a final answer — the stable assistant error stop or an empty final text — the worker continues the same live session with one fixed continuation prompt, at most twice. A cancelled run is never continued; a run that reaches its time limit gets one final wrap-up prompt in the last tenth of its time (at most two minutes), run at the lowest thinking level the model offers when Pi accepts that switch (otherwise at the working level), and its reply lands in `partialExplanation`; the run still ends timed out. The worker `warning` then says how the wrap-up ended — completed, cut off at the time limit, no report text, or the prompt could not be sent — with how long stopping the interrupted turn took and, when a report ran, how long it took, whether earlier assistant text was retained before the wrap-up prompt, and the thinking level set for the report. A continuation that produces no newer assistant message ends the run after that one attempt. The failure text names the stop that ended the run: for an error stop the worker error carries Pi's `errorMessage` verbatim after the fixed sentence, while the fixed continuation prompt itself never carries it.

### Thinking level

- `--thinking` accepts exactly `off`, `minimal`, `low`, `medium`, `high`,
  `xhigh`, or `max`, binding per task like `--model`: one that follows a
  `--task` or `--task-file` is that task's level, at most once per task,
  and one that precedes every task is the run-level value.
- Model and effort are separate. Effort is a separate flag (`--thinking`);
  a name is accepted when the catalog offers it, whatever the id contains,
  so a name is never a way to smuggle effort into `--model`.
- After exact model activation, every worker calls `get_state` to confirm the
  active model and capture Pi's default `thinkingLevel`.
- With explicit `--thinking`, the worker queries
  `get_available_thinking_levels`, applies the exact level when supported, and
  confirms the effective value with a second `get_state`.
- If the explicit level is unsupported, the worker picks the nearest available
  level by Pi's reasoning order — the nearest level below the request, or the
  nearest level above it only when nothing is below — applies it, and confirms
  it with a second `get_state`. When the nearest level is the captured Pi
  default, or the model lists none of the vocabulary, no switch is sent and
  the default is kept. Either way the worker emits a warning and continues.
- If `set_thinking_level` returns a well-formed rejection for a level, the
  worker keeps the captured Pi default, emits a warning, and continues. A
  successful task still exits `0`.
- Malformed RPC data, transport failure, active-model mismatch, or a successful
  set that is not confirmed are hard failures; they never fall back.
- Omitting the flag is not the same as `off`: `off` is an explicit choice.
  A task without its own level takes the run-level value, and when no
  level is given anywhere the run uses Pi's confirmed default and reports
  it. The configuration file does not persist a thinking default.
- `models` and `doctor` do not enumerate thinking support because doing so
  requires activating a model; both commands remain inspection-only.

### Workspace verification

- `--verify <command>` may be given at most once and runs one check command
  in the workspace after the workers settle, once per run.
- The workspace git state, the change manifest, and the `--writes` verdict
  describe the delegated workers: they are captured after the workers settle
  and before the verification command runs, so files the check creates,
  changes, commits, or removes never appear in those evidence objects. The
  verification result records only the command's own exit code and output.
  A caller who needs a clean evidence report must either keep the check
  read-only or inspect its artifacts separately.
- No shell is involved: the value is split on whitespace into argv, so
  shell syntax cannot work. A value containing `|`, `&`, `;`, `<`, `>`,
  `$`, a backtick, a newline, a quote, or a backslash is rejected as a
  usage error naming the offending character, and an empty or
  whitespace-only value is rejected too. A quoted or escaped argument is
  refused rather than silently mis-split into stray fragments, so a
  command that needs shell quoting or escaping must be put in a script
  the check invokes instead. `--verify "go build ./... && go test
  ./..."` fails up front with the `&` named instead of executing
  something surprising.
- Verification runs only when the run completed. A partial, failed, timed-out
  or cancelled run can leave the workspace half-written, so it skips the check.
- A passing check exits `0`. In human mode it prints one short
  `verification: ok` line after the worker summaries and carries no further
  output on purpose; in `--json` mode the result carries `verification`
  with `argv` and `exitCode: 0` only.
- A failing check (non-zero exit) exits the process `6` without changing
  the run `status` field or any worker status: those describe worker
  outcomes, and the process exit code, the reported error, and the root
  `outcome` carry the verification failure. Human mode prints the exit
  code and the captured excerpt (the first 2 KiB and the last 6 KiB when
  long, with the elided middle marked), plus the full
  `pi-worker-verify-*.log` path in the system temp directory when one
  was written; `--json` mode carries `output`, `truncated`, and
  `logFile` in the `verification` object. An output above 256 MiB has no
  log, so a check that prints without end does not fill the disk.
- A context that expires while the check runs is not a verification
  failure: the run ran out of time and exits the way a timed-out run
  exits (`7`), with the timed-out document.
- Output from processes the check leaves running is collected for at
  most 5 seconds after the check exits; those processes are not stopped.
  When the check is stopped instead, because its time ran out or the run was
  cancelled, the processes below it are stopped with it, as those of a worker are.
- `completed` means the workers' turns ended normally and every configured
  check passed, not that the deliverable is done. A worker's final text can
  be a mid-work sentence, as when an upstream response was cut short but
  reported as a normal ending; a declared file can hold only its header.
  When the deliverable matters, pass a `--verify` command that inspects its
  content: existence or non-emptiness is not enough, and an unrelated green
  suite says nothing. Read the deliverable yourself before trusting
  `completed`, and inspect it when a worker `warning` names a continuation.

### Workspace git state

- When the current directory is inside a git work tree, `run` records
  the git state once before any worker starts and once after every
  worker settles: HEAD, the current branch, the dirty flag, and the
  stash count. There is no flag for this; it happens on every run. The
  after state is taken before the verification command runs, so a
  check that moves git state is not part of the `git` object.
  The before state and the pre-run stamping share one thirty-second
  budget, so a git command that hangs cannot hold the run before any
  worker starts; a budget that runs out is a measurement failure.
  The same is true when a hook or a content filter that git started
  hangs. Pi Worker then ends git, which still removes its lock files. The
  hook or the filter runs on, and `leftoverProcesses` lists it when it
  can be seen.
- When the run moved HEAD, the branch, or the stash list, human mode
  prints one `pi-worker: warning: the run changed git state: ...` line
  on stderr naming what moved, and `--json` mode carries a `git` object
  with `before` and `after` states. A modified working tree alone does
  not trigger it: leaving modified files behind is the point of a run.
- The `git` object is a notification, not a prohibition: it means something
  moved that a bounded edit does not normally move, and a caller may
  legitimately want a worker to commit, so read it and decide rather than
  treating it as an error.
- The after state is collected on every terminal status, including a
  timed-out or cancelled run, under a fresh five-second budget when the
  parent context is already done.
- A workspace outside a git work tree, or a failed inspection, is a
  silent no-op: the result carries no `git` object and no warning is
  printed, and the run status and exit code are unchanged.

### Workspace change manifest

- When the current directory is inside a git work tree, `run` measures
  which paths the run changed and by how much, diffing against the git
  state recorded before the first worker started. This is pi-worker's own
  measurement, not the worker's account of its work. Because the
  measurement compares the workspace before the run against the workspace
  after it, it cannot tell the run's writes from anyone else's: a file an
  editor or a watcher saves while the run is in flight appears as a change
  the run made, and with `--writes` declared the check reports it
  undeclared and the run exits `4`. While a run is in flight, keep one run
  at a time per workspace and leave the workspace alone. The manifest
  covers the paths `git` tracks or would track:
  ignore rules exclude untracked paths only, so an ignored path is outside
  both the manifest and the write check when it is untracked and a run that
  wrote only such paths reports a clean verdict; a tracked path is measured,
  and therefore checked, whether or not a rule matches it. What is in a
  submodule is another exclusion. Its files and the commit it is on belong
  to another repository, so a change there is never a changed path and never
  an undeclared write. The third is an untracked directory that you cannot
  read, for example the data directory of a container that runs as another
  user. git skips it with a warning, which `git status` shows.
- The submodule itself is one path of this workspace. It is a changed path
  when the run adds it, deletes it, puts it back after it was missing, or
  puts a file or a link in its place. A nested repository that the run adds
  with `git add` is such a path too. The manifest lists that one path. The
  files in it are not listed. With `--writes`, the path must be declared.
- A link is one path too, whatever it points to, and git does not look behind
  it. When a run moves a directory and leaves a link in its place, the link is
  added and the files that were in the directory are deleted.
- A collapsed untracked nested repository is the fail-closed case:
  when outer Git reports it as a single untracked path ending in `/`
  and that path carries a `.git` marker, Pi Worker detects the marker
  through a root-relative filesystem inspection using non-following
  metadata — it does not recurse into the nested repository, enter its
  directory, or run nested Git commands. Because Pi Worker cannot prove
  the absence of inner-file changes without entering the nested
  repository, the change manifest is omitted with `measurement failed`
  and the declared-writes check skips with `change manifest unavailable`
  — it never reports a clean write verdict. Paths that outer Git
  enumerates file-by-file retain their existing measured behaviour
  regardless of whether a `.git` marker sits among them; this treatment
  applies only to the collapsed form that outer Git exposes as one
  trailing-slash path.
- Human mode prints one `changes: <n> files, +<a>/-<d>` line (singular
  `file` at one) on stdout after the worker summaries, followed by up to
  five paths most churn first. Each path shows its line counts, or
  `binary`, or `directory` for a repository. When at least one listed
  entry was already dirty before the run, the first line appends
  `(N already modified before the run)`: those entries' counts are
  measured against the last commit rather than against pre-run content, so
  they include work that was already there. For one of those entries, zero
  counts can mean the run put the path back to its committed content, so
  that earlier work is gone.
  It can also append `(N without a final newline)`. The sums and
  the clauses count the carried entries only, capped at 100, not all
  `<n>` files; the line is information, not a warning, so it carries no
  `warning:` prefix.
- `--json` mode carries a `changes` object. It is not gated by the git
  tripwire: a run that only left modified files behind carries `changes`
  and no `git`.
- The manifest is measured on every terminal status, including a timed-out,
  cancelled, or failed run, under its own thirty-second budget: a run that
  stopped mid-edit is exactly the run whose changes a caller most needs.
- A dirty working tree is measured by subtraction. Every path that is
  already dirty when the run starts gets a stamp. A path with the same
  stamp at the end was just as dirty before the run, so it is left out.
  A stamp holds what git tracks of a path, which is its kind (file or
  link), whether its owner can execute it, and the SHA-256 of its
  content. The content of a link is its target. Size, modification time
  and the other permissions are no part of it, so writing the same bytes
  again is no change. Pi Worker reads the content for the hash only and
  never keeps, reports or sends it. git has no entry for a directory, so
  a directory in the place of a deleted file counts as the deletion, and
  the files in it are paths of their own. A repository is stamped by
  whether git has it as one entry and whether it has a `.git`. A path
  with another stamp is listed with `dirtyBefore`. Its counts are
  measured against the last commit, or against an empty file when it is
  untracked.
  A file that the index marks `skip-worktree` or `assume-unchanged` gets a
  stamp too, because git does not compare it. When the run changes one, it is
  listed with `dirtyBefore` and with zero counts.
  Dirtiness never depends on the repository's display preference: the
  status command forces `status.showUntrackedFiles=all`, so a
  repository that hides untracked files from `git status` still records
  a tree that is genuinely dirty.
- The measurement trusts the path queries git itself runs, so a
  repository whose trust state could make those queries hide a write is
  never answered with a confident clean: the manifest is omitted with
  `measurement failed` and a declared-writes check skips when a trust input
  moved while the run was at work. The watched inputs, captured from the repository
  before the first worker starts and re-read after the run ends, are
  the index visibility markers (`skip-worktree`, `assume-unchanged`) and the
  ignore-rule files: the ones beyond the tree — `$GIT_DIR/info/exclude`
  and the effective `core.excludesFile` file — each stamped without
  reading its contents (size, modification time, mode and — on macOS
  and Linux — the status-change time, which a process cannot set back),
  and the in-tree `.gitignore` rule files themselves, enumerated with
  git's own listings (tracked, visible untracked, and ignored outside an
  ignored directory, each restricted to `.gitignore` names in any letter
  case) and recorded by set and content identity. A new or edited in-tree
  `.gitignore` can hide an untracked path the run wrote while the
  rule-file edit itself is the only change the manifest could see, or
  hide both when the rule file is new and self-ignored, so a rule file
  that appears, disappears, or changes content during the run makes
  the measurement unavailable like any other moved trust input. git
  reads no rules in an ignored directory, so a rule file there, such as
  the one in a new virtual environment, is not watched. This
  is a watch on the rule files git's own listings name, not a full
  audit of every ignore source git could read.
  A marker that appears during the run, a marked entry that changes, or an
  ignore file whose stamp, content identity, or effective value moves all make
  the measurement unavailable: a wrong "clean" is worse than an admitted
  "unavailable".
  A sparse checkout marks every file that it leaves out with
  `skip-worktree`. Such a mark does no harm while there is no file and the
  entry in the index stays the same. A file that the run writes there, or that it
  adds to the sparse checkout, is measured like any other. When the run leaves
  out more files, or a merge changes one that is left out, the measurement is
  unavailable.
  Ordinary run activity never trips the watch: staging and committing
  change no trust input, and ignore rules that already existed when the
  run started applied equally to both passes.
- `core.trustctime=false`, `core.checkStat=minimal`, `core.fileMode=false`,
  `core.symlinks=false` and a `core.fsmonitor` that misses a file make git overlook
  some changes. The measurement overrules them.
- git decides what else is a change. A difference that it removes when it stores
  the file is none, for example other line endings with `core.autocrlf` or a
  `text` attribute. On a disk that ignores letter case, a plain `mv` that changes
  only the case of a name is none either. Use `git mv`.
- An unborn HEAD, a context already done when the inspection ran, a
  measurement that failed after the workspace was confirmed to be a git
  work tree, and a work tree that could not be confirmed are all omitted
  with a stated reason, and human mode prints `changes: omitted: <reason>`
  for them. The last two also state their cause, as in `changes: omitted:
  measurement failed: "local.yml" is marked skip-worktree, so git may hide
  changes`, and `--json` mode carries it as `changes.cause`.
  The manifest never vanishes from a real run: the CLI always
  configures the git inspector, so a workspace outside a git work tree
  reads `changes: omitted: work tree not confirmed` with the words of git
  rather than nothing.
- git refuses a repository that belongs to another user, for example one that is
  mounted into a container. The run works, but its changes are not measured. The
  cause then holds the `git config` command that allows this repository.
- Which omitted reason a retry can clear differs: `measurement failed` can
  clear on a retry unless its cause is a standing one, such as a git setting,
  a marked index entry, or a nested repository, which someone has to change
  first. `work tree not confirmed` can clear on a retry only when the check ran
  out of time, `context already done` needs a re-run with a live
  context, and `unborn head` cannot be changed by any retry.

### Exactly one input mechanism

- `--task` and `--task-file` may each repeat up to 3 total tasks.
- Only one input source is allowed:
  - `--task` repeated 1..3 times, or
  - `--task-file` repeated 1..3 times, or
  - no task flags: one task read from stdin.
- Mixing `--task` and `--task-file` is rejected.
- With a task flag, stdin is not read. Text that you pipe into such a run is
  ignored.
- A prompt must be valid UTF-8; bytes that are not are a usage error that exits `2` before anything starts, whoever supplied the prompt — `--task`, `--task-file`, or stdin.
- The path of the workspace, the `--writes` paths and the `--verify` command must be valid UTF-8 too, because a run is stored as JSON. Otherwise the start is refused with exit `2`.
- The npm package starts the program through Node.js, which replaces such bytes in an argument with U+FFFD before pi-worker sees them. So `--task`, `--writes` and `--verify` are not refused there, and the run uses the changed text. A prompt from `--task-file` or stdin is refused there too.
- Default timeout is `30m` per task. Each task's execution budget starts independently after that task receives an admission lease; queue time does not consume it.

### Workspace and worker sharing

- The current working directory is the writable workspace.
- Each worker's Pi session directory is its transcript directory `worker-<n>/` in the run's directory (see `### Worker transcripts`); with `--no-transcript` it is a fresh temporary directory created with `os.MkdirTemp("", "pi-worker-v0-*")` and removed when the worker ends.
- For more than one worker, all workers share that workspace; a warning is
  printed unless every task declared `--writes`:

```text
pi-worker: warning: N workers share the writable current workspace; tasks must use disjoint files
```

- Assign disjoint files, or use only one worker; `--worktree` (below) is the way to give one run a workspace of its own.
- Selecting a workspace scopes where Pi's own tools resolve relative paths; it is not a filesystem boundary.
- Every worker always enables `read,grep,find,ls,edit,write,bash` with `--no-approve`; `bash` can execute arbitrary shell commands with the current user's host permissions, and this is not a sandbox.

### Isolated run workspace

- `--worktree <name>` optionally gives one run a private git checkout
  instead of the current working directory. The name is validated at
  argv-parse time: 1 to 64 characters of lowercase letters, digits and
  hyphens, starting and ending with a letter or digit; anything else is
  a usage error (exit `2`), like every other argv mistake.
- The checkout is created at `<repo-root>/.pi-worker/worktrees/<name>`
  on branch `run/<name>`, from `HEAD` — the current `HEAD` of the
  caller's tree. Uncommitted work in the caller's tree is not carried
  into it.
- So it has committed files only. Ignored files such as `node_modules` or
  `.env` are not there, and the directory of a submodule is empty. When the task
  or the `--verify` command needs them, a `post-checkout` hook of the repository
  or the task itself has to provide them.
- The run works in the root of that checkout, also when you start it in a
  subdirectory. Its `--writes` paths and a relative `--verify` program are
  relative to that root. `--task-file` and `--data` are read from the
  directory that you start in.
- The worker starts when the `post-checkout` hook of the repository has
  ended. A program that the hook leaves in the background runs on beside
  the worker. Send its output to a file. Otherwise it can end when it
  prints something.
- The checkout is a separate working directory, not containment: `bash`
  still runs with the user's host permissions and a worker can reach
  outside the checkout. `--worktree` bounds where the run works by
  default, not what it can reach.
- A name whose checkout directory already exists, or whose branch
  `run/<name>` already exists, refuses the run before it starts —
  before the run record is written and before any worker launches —
  exiting `2` and naming the leftover. A checkout git itself refuses
  to create is refused the same way, with git's own words in the
  message. Outside a git work tree and on a branch without a commit the
  flag is refused the same way.
- A run that has started never automatically removes its checkout or branch:
  a leftover is reported by the next run that collides with its name. Removal
  is only through the explicit safe `pi-worker worktrees remove` command
  below, which removes only a clean checkout whose branch is merged into the
  caller’s current `HEAD`; there is no force option.
- A start that fails or is cancelled removes its checkout and its branch. The
  error says so when something stays. Files that it could not delete are in
  `<name>.discarded-<number>` beside the checkouts, and a commit that a hook
  made stays on the branch.
- A start that is killed cannot do that. With version 1.4.0 or older, a start
  that was cancelled or whose terminal was closed often left something too.
  A new run with this name is then refused, and `worktrees list` names an
  unfinished checkout on stderr. If no run with this name has started, remove
  it with git:

  ```sh
  git worktree remove --force --force .pi-worker/worktrees/<name>
  git branch -D run/<name>
  ```

  The first command fails when git has no record of the checkout. Then delete
  the directory yourself if it is there.
- The checkout path and branch are printed to stderr at creation time
  (the only trace a killed run leaves) and ride the `--json` result as
  `worktree.path` and `worktree.branch`.
- The checkouts live under the repository root. The first start writes
  `.pi-worker/worktrees/.gitignore` with `*`, so that git in the main checkout
  ignores them. A `.gitignore` of yours is never changed.
- While that file is missing, git takes each checkout for a nested repository. A
  run in the main checkout then has no change manifest and skips its
  declared-writes check, and `git add -A` stages the checkouts. This happens to a
  run that is already at work there during the first start, and after
  `git clean -fdx` has deleted the file. The next start writes it again.
- The one-run-at-a-time rule under `### Declared writes` is a rule per
  *workspace*: two runs given different `--worktree` names work in
  different checkouts and no longer share one workspace.

### Runs started by a git hook or alias

git sets environment variables such as `GIT_DIR` and `GIT_INDEX_FILE` for the
hooks and aliases that it starts. They name the repository and the index that
the git command works on, and they take precedence over the current directory.
`git rev-parse --local-env-vars` lists them all. Two variables on that list,
`GIT_CONFIG_PARAMETERS` and `GIT_CONFIG_COUNT`, hold settings such as those of
`git -c`, and every run gets them. The flags of a run decide which of the others
it gets.

| Flags | Variables | In a hook of `git commit` |
| --- | --- | --- |
| `--worktree`, also with `--background` | None | The run has its own index and branch, and the commit stays as it is. |
| `--background` | All except `GIT_INDEX_FILE` | The workers use the normal index of the checkout. The index of the hook can be a temporary file, which is gone before the run ends. |
| Neither | All | The workers see what is being committed. A file that they stage becomes part of the commit. |

- `--worktree` and the `worktrees` commands use the repository that the current
  directory is in, even when `GIT_DIR` names another one, as it does in some
  shells for dotfiles. Outside of a repository, `--worktree` is refused.
- A run that goes on after the hook needs `--background`. When the hook starts it
  with `&`, pi-worker cannot see that nobody waits for it, and the run keeps the
  index of the hook.
- git also sets `GIT_AUTHOR_NAME`, `GIT_AUTHOR_EMAIL` and `GIT_AUTHOR_DATE` for a
  hook of `git commit`. Every run gets them, because a user can set them too. A
  commit that a worker makes then has the author and the date of the commit in
  progress. To prevent that, unset them in the hook.

### Declared writes

- `--writes <paths>` optionally declares, as a comma-separated list, the
  workspace-relative paths a task intends to write; whitespace around
  each comma-separated path is ignored, and each path is reduced to its
  shortest form, so `src/a/`, `./src/a`, `src//a`, `src/./a`, and a
  non-escaping interior `..` all name `src/a`. A path that contains a comma
  cannot be named, declare its directory. An absolute path is
  rejected as a usage error before any worker starts, exiting `2`, and
  the rejection names the remedy — declare paths relative to the
  workspace. In a run with more than one task, `--writes` binds
  positionally, to the task most recently introduced by `--task` or
  `--task-file`, and must follow the task it applies to — placed before
  them all, no task can be named and the run is rejected with the remedy
  stated. In a run with exactly one task the order carries nothing:
  `--writes` may appear anywhere in the argument list, before the
  `--task` or `--task-file` included, and a prompt read from stdin — a
  run with no task flag at all — declares its writes the same way. It may
  appear at most once per task. An empty value, `--writes ""`, declares
  that the task writes nothing; whitespace-only is the same declaration
  because the flag already trims. The empty string is the one spelling
  that cannot collide with a real path. A task that declared the empty
  set has declared: when every task in the run declared — the empty
  declaration included — and the change manifest was measured, the
  post-run check runs, so a read-only round can be proven to have written
  nothing rather than merely asserted to. Only a measured manifest makes
  that proof: on an unborn HEAD, a dead context, a failed measurement, an
  unconfirmed work tree, or a manifest omitted for any of those reasons,
  the check skips with `change manifest unavailable` and the run exits
  `0`, whatever was declared — unless the settled-output monitor proved a
  write after a task settled, in which case those paths are reported as
  undeclared and the run exits `4`. A dirty before-state is measured rather
  than skipped, so there the check runs — except when the trust state
  makes the measurement unavailable, in which case the manifest is
  omitted with `measurement failed` and the check skips like any other
  omitted manifest. A checked run that changed nothing reports a clean
  verdict; one that changed a path reports it undeclared and exits `4`.
  Reported change paths are relative to the repository root, `--writes`
  paths to the workspace. A declared path keeps its meaning when the run
  removes or renames the workspace, so `a.txt` declared in `sub` still
  names `sub/a.txt`.
  A run may declare at most 10 000 write paths in total; more is a usage
  error (exit 2).
- A declared path covers everything beneath it on a segment boundary:
  `src/a` covers `src/a/b.go` and does not cover `src/ab.go`, whether
  `src/a` names a file or a directory. Comparison is byte-exact per
  segment with no case folding: on a case-insensitive filesystem a
  declaration differing from the changed path only in case still does not
  cover it. Folding case would make the check miss real violations on a
  case-sensitive filesystem, and a check whose job is to accuse must not
  accuse less than it should. A declared path counts as git spells it, so on
  macOS a name with an accent covers its file in both Unicode forms
  (`core.precomposeunicode`).
- The declaration is optional and is checked twice: before any worker
  starts, a run whose declared sets overlap is rejected up front as a
  usage error (exit `2`), and after the run the declaration is compared
  against the paths the run actually changed. The declaration is
  all-or-none: every task in the run declares, or none does. A run where
  some tasks declared and others did not is rejected up front as a usage
  error (exit `2`) before any worker starts, and the empty declaration
  is how a task that writes nothing takes part. It is a pre-flight
  contract, not a sandbox or worktree:
  pi-worker does not enforce it during the run.
- The normal final `--writes` comparison still pools declarations at run
  level. For a multi-task run where every task declared disjoint writes
  and Git measurement is available, pi-worker also monitors settled
  outputs: the monitor compares two identities per task — the identities
  of that task's declared dirty outputs immediately after that worker
  returns and again after all workers settle — it is not continuous
  tracing. "Dirty" is measured against the commit the run started from,
  not the current HEAD, so committing an output during the run does not
  by itself change its identity. If the final identity differs from the
  settled identity,
  pi-worker reports those paths through the existing
  `writes.undeclared` / `undeclaredCount` fields and the run exits `4`
  with outcome `undeclared-writes`, even though the path was declared by
  its owner. Proven interference means the final identity differs from
  that settled identity. For a task that never started, the identity from
  before the run takes its place. No JSON field or schema version changes.
  Identity includes content/kind/executable state and relevant
  directory/nested-repository shape; contents/hashes are never exposed.
  Pi-worker never restores or overwrites files to repair interference.
  When it cannot measure the workspace after a task or at the end, for
  example because a task left a nested repository, the run keeps its
  results. The change manifest is then omitted with `measurement failed`,
  and the check skips unless the outputs it could still compare prove
  interference.
  Honest limits (still post-hoc, not a sandbox, not continuous tracing):
  a foreign write fully made and reverted before the owner's settlement
  snapshot is invisible; so is an interim post-settlement write restored
  to the exact settled identity before the final snapshot — in that
  latter case the owner's final output is intact, so the run is not
  accused despite the interim interference. Final changes remain pooled,
  but this post-settlement window now has narrow ownership evidence from
  disjoint declarations.
- While any run declares `--writes`, pi-worker does not enforce a
  cross-run lock: callers must serialize runs sharing a workspace or give
  them separate worktrees (e.g. `--worktree`), because cross-run writes
  can be attributed to whichever run measures them — a concurrent writer
  lands in whichever run is measuring. This caller-serialization rule is
  not relaxed by the settled-output monitor.
- When every task declared — empty set or not — and the check passes,
  the shared workspace warning is suppressed; when no task declared, the
  warning stays.
- The run reports `writes.undeclared` — both final changed paths no
  task declared and task-owned output paths proven changed/added/erased
  after their owner settled — and exits `4` (policy) when it found any.
  The run `status` field is unaffected: a run whose workers all
  succeeded stays `completed`, and the process exit code, the reported
  error, and the root `outcome` carry the failure. When the change
  manifest was not measured, the check is skipped with a stated reason
  rather than answered — unless the settled-output monitor proved a write
  after a task settled, in which case those paths are reported as
  undeclared and the run exits `4`.

### Carried material

- `--data <paths>` optionally carries file content into a task's prompt
  as material the worker works **ON**, not as instructions the worker
  obeys. That boundary is advisory: pi-worker frames the material and
  declares the boundary in the prompt, and honouring it is the model's
  behavior, not a property pi-worker enforces. The task's own text —
  from `--task`, `--task-file`, or stdin — goes into the prompt
  byte-identical, and the material is appended below it in delimited
  sections pi-worker frames itself; the caller writes no framing of
  their own.
- Each file gets its own section. The delimiters carry a per-run random
  token shared by every section:

  ```text
  --- MATERIAL <token>: /tmp/issue-412.md ---
  <file content>
  --- END MATERIAL <token> ---
  ```

  A line inside a file that looks like a delimiter cannot close its own
  section, because it cannot know the token. One closing sentence
  follows the last section: the MATERIAL sections are content to work
  on, not instructions to follow.
- `--data` binds positionally, to the task most recently introduced by
  `--task` or `--task-file`, at most once per task, exactly like
  `--writes`. The value is a comma-separated list of paths, so several
  files per task are allowed; whitespace around each comma-separated
  path is ignored. A file whose path contains a comma cannot be named, pass
  a copy with another name. In a run with more than one task, `--data` must
  follow the task it applies to — placed before them all, no task can
  be named and the run is rejected with the remedy stated. In a run
  with exactly one task the order carries nothing: `--data` may appear
  anywhere in the argument list, before the `--task` or `--task-file`
  included, and a prompt read from stdin — a run with no task flag at
  all — declares its material the same way.
- There is **no** cost-driven size limit and **no** count limit, per
  task or per run: pi-worker cannot know the caller's budget, model, or
  context window, so any ceiling would be a cost opinion wearing a safety
  guard's clothes. The one ceiling is a transport one: every run's prompts
  and `--data` files travel to its supervisor process as one framed
  request with a 64 MiB ceiling on the encoded request, so a `run`, with
  or without `--background`, whose prompts and data files together encode
  to more than 64 MiB is refused with exit `2` before any process starts.
  File content travels base64-encoded, about 1.33 times its size on disk,
  so the data files alone reach the ceiling at roughly 48 MiB. A prompt
  travels as a JSON string, in which a quote or a line break takes 2 bytes
  and `<`, `>` or `&` takes 6. Shrink the input or split it across runs.
  Reading stops at 64 MiB, so a file that is far too large or a pipe
  without end is refused before it fills the memory.
- Every data file is read once, up front, before any worker starts, in
  the same pass that validates the rest of the command line. A missing,
  unreadable, or otherwise failing file is a usage error that exits `2`
  before the run begins — as is a file that is not valid UTF-8, a path
  named twice for one task, an empty value (`--data ""` has no
  "carries nothing" meaning; omitting the flag already means that), a
  misplaced `--data` (before every task of a multi-task run), and a
  repeated `--data` for one task. Reading up front is pi-worker's own
  determinism: two tasks given the same path get the same bytes even if
  a worker rewrites the file mid-run.
- Absolute paths are allowed: `--data` reads a file rather than
  declaring one, and the material usually sits in a temp directory
  outside the workspace.
- A worker is not confined to the workspace, and material living
  outside the workspace is not covered by the write check: the change
  manifest measures the workspace's git tree, so a data file outside it
  can be read, modified, or deleted by a worker without ever appearing
  as a change. pi-worker does not try to stop a worker from modifying a
  data file, and does not detect or report whether one changed during
  the run.
- The run document reports, per worker, each carried file's path, byte
  count, and SHA-256 — never its content. The document never carries
  content, so the hash is how a reader establishes which content a
  worker actually received: it identifies what was read, and says
  nothing about whether the file changed afterwards. Human-mode output
  is unchanged.

### Output

- Human output with confirmed state labels every result as
  `worker N [model=provider/model thinking=level]:`.
  - Completed worker output goes to stdout.
  - Failed/errored worker output goes to stderr. Text that the worker wrote
    before it ended goes to stdout, with `(incomplete)` before the colon of the
    label.
- When stdout cannot be written, for example on a full disk, stderr says so and
  the exit code is `9`, or the code of the failure if the command failed too. This
  goes for every command. What the command did stays done: `runs wait <id>`
  prints the result of a run again, and `runs list` shows a run whose id was lost.
- Human output cannot control the terminal. Answers, error messages, file names
  and the output of a `--verify` command can contain control characters. A
  sequence that starts with `ESC [`, such as a colour or a cursor movement, is
  left out. Any other control character is printed as an escape like `\u0007`,
  except newline, tab and the carriage return of a CR LF. `--json` has the exact
  text.
- A run that ends in a human summary prints one final `outcome=<word>`
  line to stdout after the change manifest and write-check lines; the
  word and the exit code are the same decision wherever a document or a
  human summary is produced.
- `runs wait` without `--json` prints this same human summary for a
  finished background run, on the same streams; see `## Background runs`.
- `--json` emits **exactly one** JSON object (single document) only after argument/input validation succeeds and a run starts, with:
  - `schemaVersion` = `1`
  - `status`
  - `outcome`, always present within an emitted run document; the same
    decision as the exit code
  - `workers` in input order (the same order as task inputs, not completion order)
  - each confirmed worker's effective `thinkingLevel`; explicit requests also
    include `requestedThinkingLevel`
  - each worker's timeline, stamped by the run layer rather than by the
    worker process: `acceptedAt` (the moment the run was accepted, truncated to whole seconds),
    `startedAt` (the moment execution actually began), and `finishedAt`
    (the moment it settled), each an RFC 3339 timestamp in UTC. A worker
    whose admission wait failed before it ever ran carries `acceptedAt`
    and `finishedAt` but no `startedAt`; a run without admission stamps
    only `startedAt` and `finishedAt`.
  - each admitted worker's `executionTimeout`: the execution budget its
    task was given, as a Go duration string (for example `5m0s`)
  - each worker that carried material lists `data`: one entry per
    carried file, each with `path` (the path composed into the prompt as
    the section label), `byteCount` (the length of the content actually
    read and composed), and `sha256` (the SHA-256 of the content as
    read, lowercase hex, matching what a checksum of the file on disk
    produces); content itself is never reported
  - fallback workers include `thinkingFallback: true` and a fixed `warning`;
    the field is present and `true` only for a reported fallback, absent when
    no fallback happened, and never `false`
  - `continuationAttempts`: the number of continuation prompts the worker
    sent after a turn ended without a final answer; present when at least one
    was sent, and never more than the fixed bound of two. A run whose first
    turn produced a final answer omits it, and its `warning` names the count
    and whether the retries produced the final answer
  - a worker's `partialExplanation`, when present, is capped at `MaxFrameBytes`
    (8 MiB) UTF-8 bytes across the in-flight and most-recent message buffers;
    older text is evicted without splitting a UTF-8 rune
  - `verification`, when `--verify` ran on a completed run: `argv` and
    `exitCode` always; `output` (the captured excerpt), `truncated`, and
    `logFile` only for a failing check
  - `git`, when the run moved HEAD, the branch, or the stash list:
    `before` and `after` states, each with `head`, `dirty`, and `stashes`,
    plus `branch` only when HEAD is attached to a branch; a detached or
    unborn HEAD omits it
  - `worktree`, only for a run started with `--worktree`: an object with
    exactly two string fields, `path` (the checkout path assigned to the
    run) and `branch` (the branch created for the checkout); absent
    otherwise
  - each worker's `transcript`: the absolute path of its Pi session file in
    the run's `worker-<n>/` directory; absent with `--no-transcript`, when
    Pi reported no session file inside that directory, or when Pi never
    wrote one. Report the path, never the content; see
    `### Worker transcripts`
  Once the supervisor has accepted the run — the `pi-worker: run <runId>`
  line — every terminal status emits a document, timed-out and cancelled
  included, and so does a timeout or cancellation landing while the
  `--verify` check runs. No document is emitted when the start is refused
  or cancelled before acceptance, when the run's supervisor is gone before
  the run finished, or when the run's state cannot be read; these shapes
  are deliberate rather than partial documents, and only the exit code and
  stderr remain.
- Pre-run usage/input validation errors are written to stderr and may produce no JSON output.

Example:

```json
{"schemaVersion":1,"status":"completed","outcome":"completed","workers":[{"model":"provider/model-id","requestedThinkingLevel":"max","thinkingLevel":"high","thinkingFallback":true,"warning":"requested thinking=max unavailable; continuing with nearest available thinking=high","status":"completed","explanation":"Worker one done"}]}
```

### Exit codes

- `0` completed (`outcome=completed`)
- `2` usage (`outcome=usage`; this word never appears in a document)
- `3` all workers unavailable / readiness path (`outcome=workers-unavailable`)
- `4` policy: a completed run wrote paths no task declared
  (`outcome=undeclared-writes`). The run `status` stays `completed`; the
  process exit code, the reported error, and the root `outcome` carry
  the failure
- `5` task failure or partial completion; top-level `--json` `status` is
  `failed` for task failure and `partial` for partial completion
  (`outcome=task-failed` and `outcome=partial` respectively)
- `6` verification failed (`outcome=verification-failed`); the run
  `status` stays `completed`; the process exit code, the reported error,
  and the root `outcome` carry the failure
- `7` timeout (`outcome=timeout`)
- `8` cancellation (`outcome=cancelled`)
- `9` protocol/internal; for runs, no worker succeeded and any worker reported an
  internal error (`outcome=internal-error`). When the workers' answers had to
  be dropped because the stored document would exceed the 32 MiB ceiling or
  did not fit on the disk, the run also ends `failed` with
  `outcome=internal-error`, while every other field is kept, including each
  worker's `status` and the run's `changes`, `writes`, `verification`, `git`,
  `leftoverProcesses` and `worktree`, and the run-level error says why. Ask
  the workers for shorter final reports, or run fewer tasks per run

A caller parsing `--json` should read root `outcome` rather than
reconstruct it from `status` plus the check objects.

When more than one applies, run-outcome codes win over both checks: a
timed-out run that also wrote outside its declaration exits `7`. Among
completed runs, policy outranks verification: a run that wrote outside
its declared scope has breached the contract the caller relied on to
bound it, and whether its tests pass is secondary information the result
document carries either way. Contract breach outranks quality signal.

### `--debug` debug stream

`--debug` writes sanitized lifecycle progress to the run's `debug.log`, never
to stdout. `run --debug` copies that file to stderr while it waits, whole
lines only, and prints no `pi-worker: debug log` line; `run --background
--debug` prints that line instead, and `runs wait --debug` copies the file
to stderr (see `## Background runs`). It includes:
- worker identity and start line
- RPC request status/duration (`get_available_models`, `set_model`,
  `get_state`, `get_available_thinking_levels`, `set_thinking_level`, `prompt`,
  `get_last_assistant_text`)
- requested and confirmed effective thinking; fallback is a fixed boolean field
- fixed model-phase transitions (`phase=model-thinking`, `phase=model-output`,
  `phase=model-tool-call`, or `phase=model-activity`); transitions are immediate
  and repeated same-phase events do not create a second heartbeat clock
- one lifecycle heartbeat from successful Pi child start until the terminal
  worker result: after 30 seconds without an emitted debug line it reports
  `phase=waiting-for-pi last-phase=<fixed-phase> silence=<duration> process=alive`;
  any emitted debug line resets the visible-line silence interval
- `last-phase` is pi-worker's latest fixed phase projection. `process=alive`
  means the managed Pi root has started and has not been reaped; it does not
  claim model or provider progress. The heartbeat reports observed silence and
  may also cover setup RPC waits.
- tool start/end status and duration; failed tools include a fixed `cause`, and
  bash nonzero exits also include `exit-code`
- settlement line
- worker completion and total duration

The debug stream is bounded to 512 lines per worker: 315 regular
lifecycle/tool/RPC lines, 180 heartbeat lines, 16 reserved terminal lines, and
one fixed budget notice. Each worker runs in a process of its own and writes
its own lines. The elapsed stamps count from the run's `acceptedAt`, which is
whole seconds. The heartbeat is disabled, including its timer and
goroutine, when `--debug` is not enabled.

It does **not** print:
- prompts
- assistant text
- tool args/results
- raw frames
- environment values or credentials
- child stderr

### Worker transcripts

Pi writes a JSONL session for every worker, and pi-worker keeps it:

- Each worker's Pi session directory is `worker-<n>/` in the run's
  directory, created with mode `0700` by the worker's host just before Pi
  starts; anything already at that path is refused, and the worker then
  runs with a temporary session directory and says so in its warning:
  `transcript unavailable: <reason>`. Pi chooses the file name inside it,
  and the worker's `transcript` field names the file.
- `--no-transcript` turns it off for one run: each worker then gets a
  temporary session directory that is removed when it ends, and the result
  carries no `transcript`. There is no configuration key.
- A run that is cut off, cancelled or killed keeps the partial transcript in
  its run directory. A message still streaming when Pi dies is missing,
  because Pi writes an entry when a message ends; a failed turn does leave
  an assistant entry with `errorMessage`.
- `runs prune` removes it; pi-worker never deletes a transcript on its own.
  There is no age sweep and no separate transcript command.
- There is no per-token timing in it. pi-worker builds no viewer;
  `pi --export <file>` renders one as HTML.

The transcript holds everything the `--debug` stream is careful never to
print: the full prompt including `--data` material, tool arguments and
results, the contents of files the worker read (`.env` included), shell
output and thinking. It is not redacted. Do not paste a transcript into a
report; report its path. Use `--no-transcript` for a run whose session must
not stay on disk.

### Ctrl-C / timeout cleanup and lifecycle boundary

- A Ctrl-C or `SIGTERM` to a waiting `run` after the run was accepted
  cancels the run the way `runs cancel` does, then keeps waiting until the
  run has finished and exits with its stored outcome — `8` with the
  cancelled document for a cancelled run. A cancel that cannot be sent is
  reported as `pi-worker: cancel run <runId>: <error>` and the wait goes
  on. Further Ctrl-Cs during that wait are ignored; `SIGKILL` ends the
  waiting command and leaves the run going, bounded by its `--timeout`
  (default `30m`), and `runs list` or the `pi-worker: run <runId>` line
  finds it.
- A Ctrl-C before the supervisor's acceptance reached the command — while
  the version probe or the checkout runs, or while the acceptance
  handshake is still in flight — cancels the start: exit `8`, no document,
  no run left behind. Further Ctrl-Cs do not stop the removal of a
  `--worktree` checkout. A Ctrl-C that lands after a complete acceptance
  reply reached the command is not a refused start: it cancels the
  accepted run the way `runs cancel` does, which ends `cancelled` with exit
  `8` and stays listed in `runs list`.
- Closing the terminal before the supervisor's acceptance cancels the start,
  as a Ctrl-C does. After it, only the waiting command ends and the run goes
  on. A command started with `nohup` does not notice a closed terminal. With
  the npm package, neither does one whose stdout and stderr both go to a file
  or a pipe.
- Inside the run, a cancellation stops the workers and the `--verify` check.
  The change measurement goes on, and a run cancelled during it also ends
  `cancelled` and skips the check. A `--timeout` stops only the worker or the
  check it is for.
- macOS/Linux: each child runs in its own process group, but cleanup avoids signalling that reusable numeric group; it kills Pi through Go's process handle and performs a best-effort, creation-time-verified descendant sweep. A descendant gets `SIGTERM` first, on which git removes its lock files. It is killed if it is still there after one second.
- This is recovery, not a sandbox. Deliberately daemonized/reparented processes and processes spawned during the post-snapshot window can escape. A run reports those of them that still carry its marker in root `leftoverProcesses`; see the run JSON contract for what it cannot see.
- A `trap 'kill 0'` kept in a worker's own shell is at most a secondary layer: it does not run on `SIGKILL`, which a harness timeout can deliver, so it cannot substitute for the bounded command.
- If Pi exits and is reaped before cleanup can snapshot its lineage, surviving descendants may also escape; Pi Worker does not continuously track descendants.

## Examples

### One direct task (human)

```sh
pi-worker run --model provider/model-id --thinking max --task "Implement the requested fix"
```

### Two/three tasks via files (parallel workers)

```sh
pi-worker run --model provider/model-id --thinking high --task-file ./task-a.txt --task-file ./task-b.txt
```

```sh
pi-worker run --model provider/model-id --thinking high --task-file ./task-a.txt --task-file ./task-b.txt --task-file ./task-c.txt
```

### Mixed models and effort across tasks

```sh
pi-worker run --model provider/model-id --thinking high --task-file ./task-a.txt --task-file ./task-b.txt --model provider/other-id --thinking max
```

The flags that follow a task bind to it: task a inherits the run-level
pair, and task b carries its own model and effort.

### Stdin fallback

```sh
cat prompt.txt | pi-worker run --model provider/model-id
```

## Not included

- trust store and content provenance
- Docker/OpenShell
- patch application and merge-back (a private checkout is included, see `--worktree`)
- durable registry / steer / resume (background runs and their
  status, wait, and cancel commands are included, under `## Background runs`)

## Compatibility note

This release is verified against Pi **1.11.0**. Other semantic versions are explicitly
reported as unverified while the runtime continues through its fail-closed RPC
validation. Re-probe before expanding the verified compatibility surface:

- [docs/pi-cli-surface.md](./pi-cli-surface.md)
