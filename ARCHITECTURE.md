# Architecture

Pi Worker is a standalone adapter between an external coding agent and the
models configured in Pi.

```text
Codex, Claude, or Hermes
        -> pi-worker CLI
        -> Pi RPC
        -> selected model
```

The external coding agent remains the orchestrator. Pi Worker starts the child
workers, verifies their configuration, manages their lifecycle, and returns a
stable result.

## Product Boundary

Pi Worker owns a deliberately small contract:

- exact `provider/model` selection;
- no silent model substitution;
- separate requested and effective thinking levels;
- explicit same-model thinking fallback;
- one to three tasks executed concurrently, with results returned in request
  order;
- one aggregate JSON document and stable exit codes;
- bounded, redacted lifecycle diagnostics on stderr;
- direct CLI use without requiring an MCP host.

It is not intended to become a general subagent platform. Agent personas,
chains, long-lived pools, planning, nested delegation, and broad workflow
engines belong in Pi or its extension ecosystem.

## Runtime Design

The Go runtime communicates with Pi through its documented JSONL RPC mode. For
each worker it:

1. starts a dedicated Pi process;
2. reads the available model catalog;
3. requires an exact provider and model match;
4. activates the selected model;
5. reads session state to confirm the effective model and thinking level;
6. submits the task and waits for settlement;
7. collects the final explanation;
8. reaps the managed process and session resources.

Without `--worktree`, parallel tasks share the caller's writable workspace and
must have disjoint file ownership. With `--worktree`, they instead share the
run's private checkout and must likewise have disjoint file ownership. That
checkout is a working-directory boundary, not containment: workers retain the
user's host permissions and can reach outside it. Selecting a workspace scopes
where Pi's own tools resolve relative paths; it is not a filesystem boundary.
Pi Worker provides lifecycle management, not a sandbox.

### Admission

Every run is carried out by a detached supervisor process: `run` starts it
through the same path as `run --background` and then waits for its terminal
snapshot, reaping the supervisor child it started so a dead supervisor is
seen as gone. Every task of every run joins one file-backed machine-wide FIFO
before any Pi process starts; the supervisor enqueues the run's tickets
before it accepts the run and holds the leases. The gate is rooted beside the
configuration file (in the `admission` subdirectory) and is shared by all Pi
Worker processes that use that file.

All task tickets for one run are durably enqueued in request order before any
task waits for a grant, so a multi-task run cannot jump an older ticket.
`maxModelWorkers` (effective default 3, overridable through config only)
controls the maximum number of concurrent leased tasks. There is no daemon, no
priority, no preemption, no run-level flag, and no environment variable to
bypass admission.

Each task's queue budget is fixed at 15 minutes from the time the run is
accepted. Queue time is measured independently of `--timeout` and does not
consume the execution budget. `--timeout` is the per-task execution budget
starting after that task receives an admission lease. Verification, when
configured on a completed admitted run, gets its own same-sized budget starting
when verification begins.

Cancelling the run (a Ctrl-C to the waiting `run`, or `runs cancel`) removes
every queued ticket and cancels running workers.
A task keeps its lease until its worker has ended. A ticket that cannot leave
the queue at once, for example on a full disk, leaves it as soon as the queue
can be saved. A ticket whose supervisor is gone is removed by the next process
that uses the queue. The owner lock of the run tells whether the supervisor is
there. A run takes its tickets before it has that lock, and for that moment the
PID and the creation time of the supervisor decide. Any doubt keeps the ticket,
which then continues to occupy capacity.

## Code Layout

One run crosses three process roles. All three are the same binary. The command
starts the supervisor, the supervisor starts one worker host for each task, and
each worker host starts one Pi process.

```text
command       internal/cli -> internal/background
supervisor    background/supervisor -> internal/run
worker host   background/workerhost -> internal/pi -> Pi RPC
```

| Package | Owns |
| --- | --- |
| `internal/cli` | The command table, argument parsing, output and exit codes |
| `internal/background` | Starting, reading, waiting for and cancelling a supervised run |
| `internal/background/supervisor` | Accepting a run, driving it and storing how it ended |
| `internal/background/workerhost` | Running one Pi worker in a process of its own |
| `internal/background/roleproc` | Starting this binary in a private role, and the pipes to it |
| `internal/background/snapshot` | The state document of a run, its rules and its store |
| `internal/run` | Running the tasks of one run and turning their results into one |
| `internal/admission` | The machine-wide queue |
| `internal/pi` | The Pi process, its RPC protocol, the model and thinking checks |
| `internal/gitchange` | What a run changed in the git workspace |
| `internal/worktree` | The private checkout of a `--worktree` run |
| `internal/runlog` | The run record, the owner lock and every file name in a run directory |
| `internal/history` | The list of all runs on disk, and prune |
| `internal/contracts` | Run status, outcome and exit code |
| `internal/config` | The configuration file, its defaults and its limits |
| `internal/doctor` | The checks of `pi-worker doctor` |
| `internal/piversion` | The verified version of Pi, and reading the installed one |
| `internal/buildinfo` | What a release build writes into the binary |
| `internal/skillinstall` | Installing the agent skill, its receipt, and checking both |
| `skills` | The agent skill, which the binary contains |

`internal/gitexec` is the one place that starts and ends git for these packages
and words its failures. It also knows the environment variables that choose a
repository for git.
`internal/durable` holds the shared rules for state files, which are a safe open,
atomic replacement, directory sync, strict decoding and locks.
`internal/pipin`, `internal/releaseartifact` and `internal/releasenotice` belong to
the programs in `tools` that prepare a release. `tools/agentlist` compares the
coding agents in `internal/skillinstall` with the table that they follow.

Three rules keep the parts separate:

- The supervisor is the only writer of a run's snapshot after acceptance.
  Every other process reads it.
- `internal/run` knows nothing about process roles, snapshots or the command
  line. It receives a worker and the queue tickets, and returns one result.
- Only `internal/cli` prints results and returns the exit code of a command.

## Validation Boundary

Model and thinking values may originate in an LLM-generated command, so Pi
Worker validates them before treating them as effective configuration.

Catalog discovery alone is not sufficient. The runtime checks exact catalog
membership, activates the model, and confirms the resulting session state.
An unsupported thinking level falls back to the nearest level the model
offers (the nearest lower one, otherwise the nearest higher one), on the same
model, with an explicit warning; Pi's confirmed default is kept only when no
listed level can be applied.

This validation boundary is the main reason Pi Worker uses RPC instead of only
forwarding command-line arguments to Pi.

## Evaluated Alternatives

### Direct `pi -p`

Direct Pi is the smallest way to delegate a task:

```sh
pi -p --model provider/model --thinking high --no-session "Task"
```

It works well for lightweight use, and an external orchestrator can run several
processes concurrently. The caller must supply ordering, aggregation, timeout
and cancellation behavior, cleanup, effective-state validation, diagnostics,
and error classification.

Pi Worker packages those responsibilities behind one stable CLI contract.

### `@parke.dev/pi-subagent`

The `@parke.dev/pi-subagent@0.8.0` SDK can run Pi workers from an external Node
process without a parent Pi model turn. It provides useful lifecycle,
cancellation, stall detection, retry, worktree, usage, and cost machinery.
Citations below are relative to the published `@parke.dev/pi-subagent@0.8.0`
package.

Its current public result surface does not expose the complete effective Pi
state needed here:

- `TaskResult.thinking` echoes the requested value rather than the effective
  one: it is declared `thinking?: TaskSpec["thinking"]` at `src/types.ts:91`
  and assigned `spec.thinking` at `src/runner.ts:138`, `src/runner.ts:691`, and
  `src/orchestrator.ts:131`;
- the reported model comes from an assistant message rather than confirmed
  session state: `this.model ||= message.model` at `src/protocol.ts:170`,
  inside the `message_end` branch guarded by `message.role === "assistant"`,
  surfaced at `src/protocol.ts:261`;
- `get_state` is parsed for `sessionId`, while provider, model, and
  `thinkingLevel` are not projected to the result: the response is parsed at
  `src/protocol.ts:133-136`, which reads `event.data.sessionId` only.

The public `ChildRunner` (`src/index.ts:11`) accepts a custom `BackendAdapter`
(exported as a type at `src/index.ts:35-39`), but the built-in Pi backend and
protocol parser are not public exports: `PiBackend` (`src/backends/pi.ts:29`)
and `ProtocolParser` (`src/protocol.ts:18`) are exported by their own modules
only, and the package's `exports` map (`package.json`) covers just `.`, `./sdk`
and `./package.json`, so a deep import is not available. Using a custom adapter
would therefore move Pi protocol ownership into another local implementation.

Version 0.8.0 also exports TypeScript source rather than compiled JavaScript:
`package.json` sets `exports["."]` to `./src/index.ts`, so normal Node
consumption requires a TypeScript loader or a bundling step.

### `pi-subagent-bridge`

`pi-subagent-bridge` is prior art for the same external-orchestrator-to-Pi
direction. `pi-subagent-bridge@0.2.0` was published on 2026-07-12, before Pi
Worker. The implementation evaluated here was `pi-subagent-bridge@0.4.0`,
which provides a broad MCP surface for model discovery, parallel runs,
steering, cancellation, sessions, worktrees, events, and persisted run state.
Both pinned versions in this section — `@parke.dev/pi-subagent@0.8.0` and
`pi-subagent-bridge@0.4.0` — were the latest published on npm as of
2026-08-28.

The evaluated version's integration contract differs from Pi Worker.
Citations below are relative to `plugins/pi-subagent-bridge/server/dist/` in
the published `pi-subagent-bridge@0.4.0` tarball; paths outside that root are
given in full:

- catalog lookup is available but is not a required gate for each run: the run
  tool (`case "pi_run"` at `index.js:363-366`) calls `manager.start(...)` and
  then `manager.wait(...)`, the catalog is a separate tool (`case
  "pi_list_models"` at `index.js:367-376`), and the only other catalog call is
  in the health check at `index.js:534`;
- model and thinking arguments are forwarded without confirming effective
  session state: `run-manager.js:867-874` pushes `--provider`, `--model` and
  `--thinking` onto the child argv, and `get_state` does not appear anywhere
  in the shipped `dist/`;
- failures use MCP semantics instead of process exit codes: tool results are
  returned through `jsonResult(...)` in the `index.js` request handler, with
  `@modelcontextprotocol/sdk@^1.13.3` as the transport dependency
  (`plugins/pi-subagent-bridge/server/package.json`);
- consumers take on an MCP tool/schema surface and SQLite-backed state:
  `plugins/pi-subagent-bridge/server/package.json` depends on
  `@modelcontextprotocol/sdk`, `zod` and `better-sqlite3`,
  `plugins/pi-subagent-bridge/.mcp.json` is shipped, and the `runs` table is
  created at `tool-call-store.js:17-32` with columns including `provider`,
  `model_id` and `thinking_level`;
- the packaged installation is oriented around a Codex plugin: at
  the root `scripts/install.mjs:46` the installer probes for the agent
  binary, and at the root `scripts/install.mjs:86` it registers itself
  through that agent's plugin command; the root
  `.agents/plugins/marketplace.json` is shipped, and the root
  `package.json` maps the `pi-subagent-bridge` bin to
  `scripts/install.mjs`.

The bridge is a strong option when its richer MCP workflow is desired. Pi
Worker instead favors a small, portable CLI and mandatory state validation.

## Trade-offs

The standalone runtime keeps behavior independent of a particular
orchestrator or extension host, but it also means maintaining:

- Pi RPC compatibility;
- process and session cleanup across supported platforms;
- CLI, JSON, debug, doctor, and configuration contracts;
- Go and npm build and release verification;
- a larger test suite than a shell launcher would require.

These costs are accepted in exchange for a narrow and reproducible integration
boundary. General subagent features should continue to be delegated to the Pi
ecosystem rather than added here.

## Future Simplification

The standalone Pi RPC layer can be reconsidered if an SDK provides:

- effective provider, model, and thinking state through a stable public result;
- compiled JavaScript exports that can be consumed directly;
- a reproducible, integration-tested Pi compatibility range; the evaluated
  SDK's `peerDependencies` are the wildcard `"*"` for
  `@earendil-works/pi-ai`, `@earendil-works/pi-coding-agent`,
  `@earendil-works/pi-tui` and `typebox`
  (`@parke.dev/pi-subagent@0.8.0/package.json`).

Any replacement should preserve exact model selection, confirmed thinking, no
silent fallback, stable JSON and exit semantics, bounded diagnostics,
cancellation, and direct use from different coding agents.
