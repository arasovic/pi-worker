# JSON contracts

Every `--json` output of Pi Worker is a versioned JSON document. This page is the
v1 contract for agents and other machine consumers.

## Shared rules

- Every complete document is one JSON object followed by one LF byte.
- `schemaVersion` is required and is the integer `1`, unless a section states
  another version. The `config` document is the only exception; its current
  version is described below.
- Required arrays are always arrays, including when empty; they are never
  `null` or omitted.
- An unsupported `schemaVersion` must be rejected.
- A consumer must ignore fields it does not recognise on a
  `schemaVersion` it supports.
- Removing a field, changing a field type or enum meaning, or making a
  required field optional requires a new schema version everywhere:
  each takes away a guarantee a consumer relied on. A new field may
  stay in v1 only while both skews are covered: a reader older than
  the writer is safe when it ignores unknown fields or ships with
  the writer and can never be out of step, and a file older than the
  reader is safe only when the new field may be absent, because an
  older file lacks it. The run document persists — as `result` in
  the run's `snapshot.json` and as `result` on the finish line of its
  run record, both in the run's own directory `<state>/runs/<runId>/`
  beside its `debug.log`, `owner.lock` and `worker-<n>/` transcript
  directories (a run an older version
  started keeps its snapshot in `<state>/background/<runId>/` and its
  record in `<state>/runs/<runId>.jsonl`) — and its readers ignore unknown
  fields (the snapshot reader also refuses an unsupported
  `schemaVersion`; the run record reader does not check it), so a
  new field there must be optional (absent is valid and no validation requires it)
  or the change needs a new version.
  Config and skill receipts persist and their readers reject unknown
  fields, so any new field there, optional or not, needs a new version.
- Usage and early setup failures may write no JSON. Diagnostics and `--debug`
  output go to stderr and never become a second stdout document; that holds
  for `run --background --debug`, whose debug lines go to the run's
  `debug.log`, and for `runs wait --debug --json`, which copies them to
  stderr.

## `version --json`

All fields are required strings except `schemaVersion`:

```json
{"schemaVersion":1,"version":"dev","commit":"unknown","buildDate":"unknown"}
```

Release builds replace the three source-build sentinel values.

## `models --json`

Required fields:

- root: `schemaVersion`, `models`
- model: `provider`, `id`, `selector`

`models` is sorted by provider then ID. Every `selector` is the exact
`provider/id` form accepted by `run` and `config set`.

## `doctor --json`

Required fields:

- root: `schemaVersion`, `ready`, `checks`
- check: `name`, `status`, `message`

`ready` is a boolean. Check `status` is `ok`, `warning`, or `failed`. The six
check names and their order are `pi-executable`, `pi-version`, `config`,
`model-catalog`, `default-model`, and `workspace`. The `workspace` check is
advisory: it reports `ok` or `warning`, never `failed`, and a warning never
makes `ready` false.

A completed inspection emits the document even when readiness exit code 3 is
returned. A timed-out, cancelled, or internally aborted inspection emits no
partial document: stdout/JSON stays empty, including on the unexpected
internal-failure path (exit code `9`), where stderr carries one fixed line
and never the underlying error: when the model catalog failed, it names that
and `pi-worker models` as the command for the detailed error; otherwise it
says doctor could not complete its inspection.

## `config show --json`

The config document is both public output and durable input. The current
version is schema 2:

```json
{"schemaVersion":2,"defaultModel":"provider/model","maxModelWorkers":3}
```

**Schema 2 (current).** `schemaVersion` must be the integer `2`. `defaultModel`
is optional and may be an empty string; otherwise it must be one exact
`provider/model` selector. `maxModelWorkers` is required and must be a positive
integer. Loading rejects unknown fields, trailing data, invalid selectors,
unsupported schema versions, and zero or negative `maxModelWorkers`.
`maxModelWorkers` is the machine-wide admission capacity (default 3,
config-only; no run or environment variable override).

**Schema 1 (accepted, migrated in memory).** A schema-1 document is accepted
when it does not contain `maxModelWorkers`; `defaultModel` may be absent and
is then the empty string, exactly as in schema 2. On load it is returned as a
schema-2 `Config` with `maxModelWorkers` set to `3`; the original on-disk
content is not rewritten. A schema-1 document that contains `maxModelWorkers`
is rejected.

On output both `defaultModel` and `maxModelWorkers` always appear, and
`schemaVersion` is always `2` — even when the on-disk file was schema 1.

**Config setters.** `config set default-model` queries the model catalog,
updates only `defaultModel`, and preserves `maxModelWorkers`.
`config set max-model-workers` never queries the model catalog, updates only
`maxModelWorkers`, and preserves `defaultModel`. Both setters persist the
result as schema 2.

Loading also distinguishes an absent file from a dangling link: a missing
`config.json` is a valid empty configuration (exit `0` for `config show`,
`run` reading a default, `doctor` warning), while a `config.json` that is
itself a symbolic link whose target does not exist fails every read path
with a clear dangling-link error and leaves the link untouched. Only the
final component produces that error: a dangling link in a parent directory
is an ordinary missing file, and a link whose target exists resolves like
any other document.

## `skill receipt-path --json`

Required fields are `schemaVersion` and the absolute string `receiptPath`.

## `skill install --json` and `skill status --json`

Both print the same document. `skill install` prints it after the installation.

Required root fields:

- `schemaVersion`
- `receiptPath`
- `status`
- `verifiedTargets`
- `trackedTargets`
- `affectedTargets`
- `recovery`
- `externalInspection`

`status` is `verified`, `missing`, `blocked`, `drifted`, `skipped`, `failed`, or
`stale`. `verifiedTargets`, `trackedTargets`, and `recovery` are string
arrays. The two target arrays name a linked skill differently. When
`trackedTargets` has the link `~/.claude/skills/pi-worker`, a verified one is in
`verifiedTargets` as its directory `~/.claude/skills`. Both are absolute paths.
Each affected target has exactly `path`, `state`, and `recovery`;
`state` is `unmanaged`, `drifted`, or `conflicting`. Only installs by 1.4.0 and
older versions recorded `unmanaged`. The root `recovery` is empty when `status`
is `verified` or `skipped`, and has the command `pi-worker skill install`
otherwise. The `recovery` of an affected target says what to do before that.

The optional root fields `installerVersion` and `programVersion`, when present,
are strings. `installerVersion` is the version recorded when the install ran;
`programVersion` is the version of the binary producing the document. Both are
reported without a leading `v` and are omitted when their value is empty, so a
missing receipt omits both fields. A valid receipt reports `installerVersion`,
and the running program reports `programVersion` (including `dev` for a source
build); the fields are not limited to `status: "stale"`. `stale` means every
managed file still matches the receipt but the two versions differ, ignoring a
single leading `v` on either side; a source build with `programVersion: "dev"`
never reports `stale`. Like the other non-verified statuses, `stale` exits `3`.

`externalInspection` always has `state` and `targets`. Its state is
`performed` or `unavailable`. `unavailable` always carries an empty target
array. Every performed target has `path` and an identity of `current`,
`unknown`, or `none`.

The state is `performed` only when every resolved global target was inspected.
Any resolver or target-read failure discards partial findings and reports
`unavailable`, with the reason on stderr. External findings are informational
and never change the exit code.

## `runs list --json`

The root object has exactly `schemaVersion` and `runs`. `runs` is always an
array, ordered newest first, and includes every run: each run directory
`<runId>/` inside the records directory (read from its `snapshot.json`),
the `.jsonl` records older versions wrote into the records directory, and
the run directories older versions kept in the background directory. A run
found both as a run directory and as a `.jsonl` record is listed once, as
its run directory, because the snapshot is the state `runs status` and
`runs wait` read. Each entry has exactly these fields:

- `runId`: the run directory name; for an older `.jsonl` record, its
  filename without `.jsonl`
- `startedAt`: the start timestamp, or `""` when the start fields are
  unreadable; for a run directory, its `acceptedAt`
- `workspace`: the recorded workspace, or `""` when unreadable
- `tasks`: the number of recorded tasks, or `0` when unreadable; for a
  run directory, its worker count
- `models`: the models the run's tasks named, in task order and without
  repeats, or `[]` when there are none or the start fields are unreadable
- `outcome`: the run's own root `outcome` (one of the words in the
  `run --json` outcome table) once it finished, otherwise `error`, `running`,
  `interrupted`, or `unknown`; a finished run directory reports its own
  outcome, `running` while its owner lock is held (for an older run without
  one, while its supervisor is alive), `interrupted` when the owner is gone
  before it finished, and `unknown` when its state cannot be read
- `path`: the run directory; for an older `.jsonl` record, that file

No root or entry field is omitted. Missing or unreadable display fields use
their zero values. A foreground record with no usable start line remains an
entry with `outcome: "unknown"` and its filename-derived `runId` and `path`;
its other entry fields carry their zero values. A run directory whose
snapshot cannot be read is likewise an entry with `outcome: "unknown"`, its
directory-derived `runId`, and its run directory as `path`. A successful command
exits `0`, including when `runs` is empty. Usage errors exit `2`; a records-
directory or older-background-directory resolution or read failure exits `9`. Those
failure paths emit no JSON document.

## `runs prune --json`

The root object has exactly `schemaVersion`, `deleted`, `keptNewest`,
`keptRunning`, and `keptUnreadable`:

- `deleted`: the run IDs actually deleted, as a string array. IDs cover every
  layout — a run directory in the records directory, a legacy background run
  directory, a flat `.jsonl` record — and each run is listed once: a run found
  in several of them is deleted from all of them
- `keptNewest`: the number of runs retained by `--keep`, capped at the number
  of runs found; a run found in several layouts counts once
- `keptRunning`: run IDs spared because their runs are still running,
  including a run directory whose owner lock was held at the moment of its
  delete
- `keptUnreadable`: run IDs spared because their records could not be safely
  classified

All three ID arrays are always present and non-null, including when empty; no
root field is omitted. `--json` requires `--yes`: without it, prune emits no
document and exits `2` before resolving the records directory. A successful prune exits `0`, including when nothing is deleted. A
records-directory or background-root resolution, read, or open failure exits
`9` and emits no document. A delete failure or cancellation exits `9` after selection and emits
the document, reporting the IDs known to have been deleted or kept.

## `worktrees list --json`

The root object has exactly `schemaVersion` and non-null `worktrees`.
`worktrees` is always an array, ordered by `name` ascending, including when
empty; it is never `null` or omitted. Each entry has exactly `name`,
`path`, `branch`, `dirty`, and `merged`:

- `name`: the worktree name (the directory name under
  `<root>/.pi-worker/worktrees`)
- `path`: the absolute checkout path
- `branch`: the branch name (`run/<name>`)
- `dirty`: `true` when the checkout has uncommitted changes
- `merged`: `true` when the branch is merged into the caller’s current `HEAD`

A worktree that is broken or still being made is not in the array. A line on
stderr names it and says why.

A successful command exits `0`, including when `worktrees` is empty. Usage
errors exit `2`; a repository-root resolution or worktree-inventory failure
exits `9`. Those failure paths emit no JSON document.

## `worktrees remove --json`

`--json` requires `--yes`; without it, `worktrees remove` emits no document
and exits `2`. A successful removal exits `0` and the root object has exactly
`schemaVersion` and `removed`. `removed` has exactly `name`, `path`, and
`branch`:

- `name`: the removed worktree name
- `path`: the absolute checkout path that was removed
- `branch`: the branch that was removed (`run/<name>`)

Successful removal removes the checkout first and then its exact branch.
Files git ignores in the checkout are deleted with the checkout. If
branch deletion fails after checkout removal, the command makes one bounded
non-force attempt to restore that exact checkout from the still-existing
branch and still exits `9` without success output. If restoration also fails,
the error reports both failures and the branch remains available for manual
recovery. When a file of the checkout cannot be deleted, the worktree and its
branch are gone all the same, the error names the file, and the command exits
`9`. `worktrees remove --json` emits no success document on any of these failure
paths.

Refusals (worktree not found, broken or unfinished, in use, checkout dirty,
branch not merged, work in a submodule that is nowhere else, or missing `--yes`)
and inventory or removal failures emit no success document: refusals exit `2`,
resolution or mutation failures exit `9`.

## `run --background --json`, `runs status --json`, `runs wait --json`, `runs cancel --json`

All four print the background run snapshot the supervisor persisted, on one
line. There is no second shape — `run --background` prints the accepted state,
the read commands print whatever state is durable when they read, and
`runs cancel` prints the one snapshot it read before requesting a stop. A
cancel that lands after the supervisor accepted cancels the run, and
`run --background` then prints the finished run's `run --json` document and
exits with its code (`8`). The one
difference is that the `run --background --json` acceptance document leaves out
each task's `prompt` and `promptTruncated`, because the caller has just supplied
them; `runs status --json`, `runs wait --json`, and `runs cancel --json` print
the stored snapshot with them. Reading a stored snapshot ignores fields it
does not recognise, so an older binary reads a snapshot a newer one wrote; an
unsupported `schemaVersion` is refused.

Required root fields are `schemaVersion` (`1`), `runId`, `state`,
`terminal`, `acceptedAt`, `updatedAt`, `workspace`, `supervisor`, and
non-null `workers`. `state` is `accepted`, `running`, `completed`,
`partial`, `failed`, `timed-out`, or `cancelled`. `terminal` says whether
the run has finished; only a terminal document carries `status`,
`outcome`, and `result`, and `result` is exactly the `run --json`
document described above. `worktree` is present only for a run that works
in a managed private checkout. `error` is optional and appears only on a
terminal document whose run ended with a run-level error — for example a
`--verify` command that could not start. It holds the text `run`
prints after `pi-worker: ` on stderr, which the `result` document has no field
for. A snapshot written before this field existed simply lacks it. A worker
whose process identity could not be recorded fails the run as an internal
failure even when its task completed; its `result.changes` are still listed.

Each entry of `workers` carries `workerId` (1-based, request order),
`state`, `acceptedAt`, `queueDeadline`, `executionTimeout`, and `task`;
`startedAt`, `finishedAt`, `process`, `activity`, and `result` appear once
the worker has reached the phase that produces them. Worker `state` is
`queued`, `running`, `completed`, `failed`, `timed-out`, `cancelled`,
`unavailable`, or `error`.

`task` is each worker's read-only projection of the task it accepted:

- `model`: the model selector the task asked for
- `thinkingLevel`: the thinking level the task requested, as given; it may
  be empty when none was requested. It is not the level the worker ran at;
  that is `result.thinkingLevel`
- `prompt`: the task prompt, cut to at most 4096 bytes on a UTF-8
  character boundary; the worker always received the full prompt
- `promptTruncated`: `true` when `prompt` was cut
- `writesDeclared`: whether the task declared a write set at all. `false`
  means no declaration; `true` with `writes` absent means the task
  declared an empty set (read-only)
- `writes`: the declared paths in their shortest form, present only when
  non-empty
- `data`: one entry per data file composed into the prompt, with `path`,
  `byteCount`, and `sha256`; never the content

`activity` is present once a running worker has reported Pi activity. It is
reported on every tool start and otherwise at most every 10 seconds, and it
carries `lastEventAt` (the moment of the last observed Pi event), `toolCalls`
(the number of tool calls Pi has announced so far), and `lastTool` (the most
recent tool name, absent before the first tool call). Pi also announces a call
that it then does not run, because the tool is unknown, the arguments are not
valid or were cut off, or the turn was aborted first. `lastTool` is one of the
built-in tool names or the fixed unknown placeholder — never tool arguments,
output, or any other Pi text. The last activity reported stays in the
terminal record after the run finishes.

A `runs wait` whose bound arrived first prints the latest non-terminal
document — `terminal` is `false` and there is no `result` — and says on
stderr, never in the document, that the wait ran out; the exit code is `7`.
A run whose supervisor is gone before it finished makes `runs status` and
`runs wait` print the stored snapshot, still non-terminal, and say on stderr
with exit `9` that the supervisor is no longer there.

## `run --json`

Required root fields are `schemaVersion`, `status`, `outcome`, and non-null
`workers`. Root status is `completed`, `partial`, `failed`, `timed-out`, or
`cancelled`. Workers remain in request order even when concurrent completion
order differs.

`run --json` without `--background` prints this document once its run has
finished: it is the `result` of the run's terminal snapshot, the same
document `runs wait --json` and `runs status --json` carry as `result`.
Every run the supervisor accepted prints it, timed-out and cancelled runs
included, and a run that ended with a run-level error prints it after the
`pi-worker: <error>` line on stderr. No document is printed when the start is
refused or cancelled before acceptance, when the run's supervisor is gone
before the run finished, or when the run's state cannot be read; exit code
and stderr carry those.

An oversized result does not leave the run unreadable. When a finished run's
snapshot would exceed the 32 MiB ceiling the store reads with, or does not fit
on a full disk, pi-worker stores a reduced document instead: each worker's
`explanation` and `partialExplanation` are dropped and every other field stays,
including each worker's `status` and the run's `changes`, `writes`, `verification`,
`git`, `leftoverProcesses`, and `worktree`. The error
pi-worker reports — the `pi-worker:` line on stderr, or `error` in a `runs`
snapshot — says the result was too large to store. A run that would
otherwise have been `completed` is stored `failed` with `outcome`
`internal-error` and exit code `9`, its answers dropped; a run that already
had another outcome keeps that outcome, status, and exit code, and the error
still says why the answers are missing. If the reduced snapshot is still too
large to store, the run ends `internal-error` (exit `9`) as before.

Queue timeout introduces no new JSON field. Each timed-out ticket uses the
existing per-worker `timed-out` status. Root `outcome` is `partial` when at
least one task completed and a sibling timed out while queued (completed
sibling results are retained), and `timeout` when every queued task timed out
with no completed sibling.

`outcome` is a required field added in v1, and `schemaVersion` stays
`1` because no stored run document lacks it: it shipped in 0.3.0,
before the run document first persisted (the run record's finish line
in 0.6.0, the background snapshot in 0.9.0). The background snapshot
reader relies on that, since it requires `result.outcome` to equal the
snapshot's `outcome`. A required field added now would not get that
pass. Within an emitted
run document, root `outcome` is always present, as is `changes` (the
CLI always configures the git inspector): unlike `writes` and `git`,
the two have no absent form, so they are never read by
presence. Its value is the same decision as the exit code, in words,
from one place in the code:

| `outcome` | exit code |
| --- | --- |
| `completed` | `0` |
| `workers-unavailable` | `3` |
| `undeclared-writes` | `4` |
| `task-failed` | `5` |
| `partial` | `5` |
| `verification-failed` | `6` |
| `timeout` | `7` |
| `cancelled` | `8` |
| `internal-error` | `9` |

Exit `5` joins two words: `task-failed` for a run whose status is
`failed`, and `partial` for one whose status is `partial`. The `usage`
word has no row because a usage error fails before a run exists and it
never reaches a document.

`completed` means the run finished and no check contradicted it. It does
not mean every check ran: a skipped write check leaves `outcome` at
`completed`, and `writes.skipped` is where a caller learns the question
went unanswered.

Every worker requires:

- `model`: the requested exact selector
- `status`: `completed`, `failed`, `timed-out`, `cancelled`, `unavailable`, or
  `error`

Worker fields are conditionally present:

- `requestedThinkingLevel`: present for an explicit request
- `thinkingLevel`: present after Pi reports an effective level
- `thinkingFallback`: present and `true` only for a reported fallback
- `warning`: present with a fallback or other worker warning. A run that
  reaches its time limit and spends its reserve on the final wrap-up prompt
  appends one line saying how that wrap-up ended, as `timeout wrap-up:
  stopping took <d>; report completed after <d>; earlier text: <present|none>;
  report thinking: <level>`, `timeout wrap-up: stopping took <d>; report cut
  off at the time limit after <d>; earlier text: <present|none>; report
  thinking: <level>`, `timeout wrap-up: stopping took <d>; no report text
  after <d>; earlier text: <present|none>; report thinking: <level>`, or
  `timeout wrap-up: stopping took <d>; report prompt could not be sent;
  earlier text: <present|none>; report thinking: <level>`. `<d>` is a duration
  rounded to the millisecond; the first names how long stopping the interrupted
  turn took, the second (when present) how long the report took. The
  `earlier text` clause says whether assistant text was retained immediately
  before the wrap-up prompt, i.e. whether `partialExplanation` would have
  carried earlier text had the report added none. The `report thinking` clause
  names the level set for the wrap-up report, which is the lowest level the
  model offers when that is lower than the working level and Pi accepted the
  switch, otherwise the working level; `thinkingLevel` still names the working
  level. A worker of a `run --background --debug` run whose debug file could
  not be opened runs without its debug lines and appends `debug log
  unavailable: <reason>`, joined to an earlier warning with `; `. A worker
  whose transcript directory could not be created keeps its Pi session in a
  temporary directory, reports no `transcript`, and appends `transcript
  unavailable: <reason>` the same way.
- `explanation`: present when final assistant text exists
- `partialExplanation`: present when the run ended without a final
  assistant text but retained assistant text exists; carries the most
  recent retained assistant text, which may precede the message in flight,
  is at most `MaxFrameBytes` (8 MiB) in UTF-8 bytes, and never appears
  together with `explanation`. On a timeout it carries the worker's final
  wrap-up report when the model wrote one, and the `warning` says how that
  wrap-up ended.
- `error`: present when the worker reports an error. When the latest assistant
  `message_end` has the stable `stopReason: "error"`, the worker reports
  `upstream/model turn ended with an error: <errorMessage>`, carrying Pi's own
  `errorMessage` verbatim after the fixed sentence; no classification,
  dictionary, or rewriting is applied. When that message carries no
  `errorMessage`, the worker reports the fixed sentence alone, with no colon.
  This does not claim that no text existed or attribute the error to a
  particular provider mechanism. Text emitted by that failed turn is partial
  evidence in `partialExplanation`, never a final `explanation`. A newer
  assistant message supersedes the prior classification and error text; user
  and tool-result messages do not, and a missing or malformed stopReason does
  not inherit an earlier error. A turn that settles without a final answer —
  the stable error stop or an empty final text — is continued on the same
  session with one fixed prompt, at most twice; a cancelled run is never
  continued; a run that reaches its time limit is not continued either but
  gets the one wrap-up prompt described above (its reply lands in
  `partialExplanation`, the run still ends timed out). When a continuation
  turn starts no newer assistant message, the run ends after that one attempt
  instead of spending the bound: nothing about the conversation changed, so
  the same stop repeats deterministically. The failure text names the stop
  that ended the run: the error wording above for an error stop, and the
  generic empty-answer wording for an empty final text. The
  `partialExplanation` accounting stays as above. Pi's error text is reported
  only in `error`; the fixed continuation prompt never carries it.
- `continuationAttempts`: present when the worker sent at least one
  continuation prompt after a turn that ended without a final answer; the
  number of those prompts: one or two, never more than the fixed bound. A
  run whose first turn produced a final answer omits it. When present,
  the worker `warning` names the count and whether the retries produced the
  final answer.
- `data`: present only when the task carried `--data` files; one entry
  per carried file, each with `path`, `byteCount`, and `sha256`
- `usage`: present only when at least one assistant message reported a
  non-zero usage figure; the token counts and dollar figures Pi
  computed, passed through unchanged
- `cacheWarmUsage`: present only when Pi reported at least one
  cache-warm request with a non-zero figure; the same fields as `usage`;
  Pi's figures for the requests Pi sent on its own to keep the
  provider's prompt cache alive while a tool ran; not part of `usage`
- `transcript`: the absolute path of the worker's Pi session file,
  `<state>/runs/<runId>/worker-<n>/<file>.jsonl`, whose name Pi chooses.
  Absent when the run was started with `--no-transcript`, when Pi reported
  no session file or one outside that directory, and when Pi never wrote it
  (Pi creates it with the first message). The file holds the whole
  session — the prompt, tool arguments and output, file contents the
  worker read, thinking — unredacted; report the path, never the content.
  pi-worker never deletes it on its own; `runs prune` removes it with its
  run.
- `acceptedAt`, `startedAt`, `finishedAt`: the run layer's own timeline
  record, stamped from what the controller accepted and executed rather
  than reported by the worker, RFC 3339 in UTC. `acceptedAt` is present
  only when admission is configured; `startedAt` is absent for a worker
  that never began execution, such as one whose queue wait failed
- `executionTimeout`: present only when admission is configured; the
  Go duration string of the execution budget the task was given

A background run whose controller result could not be recorded in its
terminal snapshot reports each worker with only `model`, `status`
(`error`) and `error`, which carries the cause; every other worker field,
including `acceptedAt`, `startedAt` and `finishedAt`, is absent there, and
the snapshot's worker records still hold the run's own timeline in
`acceptedAt`, `startedAt` and `finishedAt`.

Partial text reporting is additive and optional, so `schemaVersion`
stays `1`. Worker `partialExplanation` appears only when a run ended
without a final text — timed out, cancelled, or failed before
settlement — and retained assistant text exists. It carries the most
recent retained assistant text, which may come from the message preceding
the one in flight when that message has no assistant text. The two retained
message buffers share one `MaxFrameBytes` (8 MiB) UTF-8 byte budget; when the
budget is exceeded, older text is evicted, including the oldest prefix of the
current message when necessary. It is never present together with
`explanation`: a consumer reading `explanation`
can always assume the model finished, so truncated text under that name
can never turn an interrupted run into a complete-looking answer.

Carried material is additive and optional, so `schemaVersion` stays `1`.
Per worker, `data` appears only when the task carried `--data` files, in
the same order the files were declared:

- `path`: always present; the path exactly as the caller wrote it on
  `--data`, used as the prompt's section label. It is not rebased: a
  relative `--data` path stays relative to the directory the command ran
  in
- `byteCount`: always present; the length of the content actually read
  and composed
- `sha256`: always present; the SHA-256 of the content as read, lowercase
  hex, matching what a checksum of the file on disk produces

Content is never reported: the document carries the path, the byte
count, and the hash, nothing more.

Usage reporting is additive and optional, so `schemaVersion` stays `1`.
Worker `usage` appears only when at least one assistant message reported
a non-zero usage figure; the numbers are Pi's own, copied unchanged —
`cost` is in US dollars as Pi computed it, and pi-worker derives no
price of its own. The field is present when a message reported a
non-zero figure, and absent otherwise — including when the provider
reported nothing but zeros: a completed run cannot genuinely consume
zero tokens, so an all-zero report is no measurement. `cacheWrite1h`
and `reasoning` are present only when some message reported them.

Transcript reporting is additive and optional, so `schemaVersion` stays
`1`: worker `transcript` may be absent, and a snapshot an older binary
reads keeps working because its reader ignores the unknown field.

Cache-warm reporting is additive and optional, so `schemaVersion` stays
`1`. Whether Pi warms at all is Pi's own global setting, which pi-worker
neither reads nor changes. Worker `cacheWarmUsage` appears only when Pi
reported at least one cache-warm request with a non-zero figure; it is
absent when no warm request was reported, and a warm frame with missing,
malformed or negative figures is skipped rather than reported. The run's
full spend is `usage` plus `cacheWarmUsage`.

Verification is additive and optional, so `schemaVersion` stays `1`. Root
`verification` appears only when `--verify` ran on a completed run; a run
without the flag, or one that did not complete, carries none. The evidence
objects describe the delegated workers after they settle: workspace git
state, the change manifest, and the `--writes` verdict are captured before
the verification command runs, so files the check creates, changes,
commits, or removes never appear in them. The verification result records
only the command's own exit code and output; a caller who needs a clean
evidence report must keep the check read-only or inspect its artifacts
separately. Output from processes the check leaves running is collected
for at most 5 seconds after the check exits; those processes are not
stopped, and such a check that exited `0` passes.

- `argv`: the check command split into argv (always present)
- `exitCode`: the process exit code (always present); a passing check
  carries no other field
- `output`: present only for a failing check; the captured stdout and
  stderr in order, reduced to its first 2 KiB and last 6 KiB with the
  elided middle marked when `truncated`
- `truncated`: present and `true` only when the capture exceeded the
  excerpt budget
- `logFile`: present only when a truncated capture was also written in
  full to a `pi-worker-verify-*.log` file in the system temp directory;
  carries that file's absolute path. An output above 256 MiB has none

The worktree result is additive and optional, so `schemaVersion` stays `1`.
Root `worktree` is present only for a run started with `--worktree`; it is
absent otherwise. When present, it is an object with exactly two string
fields:

- `path`: the checkout path assigned to the run
- `branch`: the branch created for the checkout

Git state is additive and optional, so `schemaVersion` stays `1`. Root
`git` appears only when a run moved the workspace's HEAD, its branch,
or a stash entry appeared or disappeared between the start and the end
of the run; a modified working tree alone (only `dirty` differing) does
not produce it. The after state is captured before the verification
command runs, so a check that moves git state is not part of the `git`
object. When present it carries `before`, `after`, and
optional `stash`; `before` and `after` each with:

- `head`: always present; the empty string when the branch is unborn
- `branch`: present only when HEAD is attached to a branch (a detached
  HEAD omits it)
- `dirty`: always present; true when the working tree has uncommitted
  changes
- `stashes`: always present; the number of stash entries

`stash` is present only when a stash entry appeared or disappeared
between the start and the end of the run. It carries `added` and
`removed`, each optional and omitted when empty, as arrays of
`"<sha> <subject>"` strings in `git stash list` order (newest first).
Entries are compared by identity, so a `stash@{N}` index shift is not
a change.

The change manifest is additive and optional, so `schemaVersion` stays `1`.
The `omitted` enum is not byte-identical to 0.3.1's: `dirty before-state`
retired — 0.4.0 measures a dirty tree instead of omitting it — and `work
tree not confirmed` arrived. The retirement takes away no guarantee: no
field was removed, no type changed, and no value a 0.4.0 document still
emits means anything different than it did — a consumer branching on the
retired reason finds that branch unreachable, not misread — while a bump
to `2` would make every 0.3.1 consumer reject all output, a total break
to signal a change that is not one.
Root `changes` never vanishes from real output: the CLI always configures
the git inspector, and with one configured the field always carries a
value, a measurement or an omission reason. A run that ended without a
controller result — the failed terminal snapshot, `outcome`
`internal-error` — carries `omitted: "measurement failed"`, the same
reason a failed measurement reports, and the error of the run as its
`cause`. Only a controller built without the
git inspector omits the field entirely. Unlike `git` it is not gated by a
state change: a run that only left modified
files behind still carries it, because those files are what it names. It
carries either a reason it could not be measured or the measurement:

- `omitted`: present only when the manifest could not be measured; one of
  `unborn head`, `context already done`, `measurement failed`, or
  `work tree not confirmed`. `files` and `truncated` are absent then, and
  `totalFiles` is a `0` that means nothing
- `cause`: present only with `measurement failed` and
  `work tree not confirmed`. It names what stopped the measurement, for example
  `"local.yml" is marked skip-worktree, so git may hide changes`,
  `".gitignore" changed during the run, so git may hide changes`,
  `nested repository "app" cannot be measured`, or a git command with its
  error. It is free text for whoever fixes the cause. Its wording can change
  in any release, so do not match on it. The field is additive and optional,
  so `schemaVersion` stays `1`. A result stored by an older version lacks it
- `totalFiles`: always present; the true number of changed paths, before the
  entry cap. A measured run that changed nothing carries `0` rather than
  omitting the field
- `files`: present only when at least one path changed; capped at 100
  entries
- `truncated`: present and `true` only when the cap dropped entries

Each entry in `files` carries:

- `path`: always present; the path relative to the repository root (not
  to the workspace: a run started in a subdirectory reports that
  subdirectory's files with its prefix, e.g. `sub/file.txt`). A byte that is
  not valid UTF-8 reads as U+FFFD
- `status`: always present; exactly one of `added`, `modified`, `deleted`
- `added` and `deleted`: always present; the line counts, both `0` for a
  binary file. The content of a link is its target, so a new link counts as
  one added line, whatever it points to
- `binary`: present and `true` only when git reported the file as binary
- `directory`: present and `true` only when the changed path is itself
  a directory. That is a submodule, or a nested repository that was added
  to git. git tracks it as one entry, so the files in it are not listed.
  Its `status` is `modified` when it was missing before the run and is
  back. A collapsed untracked nested repository has no entry (see
  `omitted: "measurement failed"` below). `added` and `deleted` carry no
  meaning on a directory entry and are both `0`; `binary` carries no
  meaning and is absent; `noFinalNewline` never accompanies the entry.
  `path` is the canonical repository-root-relative path, so the same path
  can never appear twice under two spellings. The field is additive and
  optional, so `schemaVersion` stays 1.
- `dirtyBefore`: present and `true` only when the path was already dirty
  before the run started; the line counts are measured against the last
  commit rather than against the pre-run content, so they include work
  that was already there and the run's share cannot be separated out.
  A `dirtyBefore` entry with zero counts can mean the run put the path
  back to its committed content, so that earlier work is gone.
  A file that was marked `skip-worktree` or `assume-unchanged` before the
  run counts as dirty too. git does not compare it, so its counts are `0`.
- `noFinalNewline`: present and `true` only when the file's last byte is
  not a newline; it is descriptive, not a verdict — it makes no claim
  that this is wrong and no claim about who did it. Together with
  `status: "added"` it means the run produced the file that way;
  together with `status: "modified"` it is ambiguous, because the file
  may have been like that before the run. It is an attribute of listed
  files, so a path the cap dropped carries no field. An absent field
  means either that the file ends with a newline or that it could not
  be examined; the field asserts something only when present

`work tree not confirmed` is the reason the inspector could not confirm a
work tree: the directory is not in one, git is missing entirely, git refuses
the repository, or the check ran out of time. `cause` says which one it was,
mostly in the words of git. The reason is
distinct from `measurement failed`, which covers the other failure
positions: a guard that passed and a later command that failed, a
repository that is no longer in its place when the run ends, for example
because the run removed its `.git`, and a trust input that changed while the
run was in flight. `cause` says which one it was. The trust paragraph
below names each input and why a moved one makes the
manifest unavailable rather than clean.

The manifest is measured against the git state recorded before the first
worker started, so a run that committed its own work still lists the files
it changed, and before the verification command runs, so a check that
writes files is not part of the manifest. Because the measurement
compares the workspace before the run against the workspace after it, it
cannot tell the run's writes from
anyone else's: a file an editor or a watcher saves while the run is in
flight appears as a change the run made, and with `--writes` declared the
check reports it undeclared and the run exits `4`. While a run is in
flight, keep one run at a time per workspace and leave the workspace
alone. Every path that is already dirty when the run starts gets a stamp. A
path with the same stamp at the end was just as dirty before the run, so it
is left out. A stamp holds what git tracks of a path, which is its kind
(file or link), whether its owner can execute it, and the SHA-256 of its
content. The content of a link is its target. Size, modification time and
the other permissions are no part of it, so writing the same bytes again is
no change. Pi Worker reads the content for the hash only and never keeps,
reports or sends it. git has no entry for a directory, so a directory in the
place of a deleted file counts as the deletion, and the files in it are paths
of their own. A repository is stamped by whether git has it as one entry and
whether it has a `.git`. When git lists the files of a repository one by one,
as in the shapes below where the index knows the directory, each has a stamp
of its own. A path with another stamp is listed with `dirtyBefore` true. Its
counts are measured against the last commit, or against an empty file when it
is untracked.

The measurement trusts the path queries git itself runs, so a
repository whose trust state could make those queries hide a write is
never answered with a confident clean: the manifest is omitted with the
`measurement failed` reason, and a declared-writes check skips, when
a trust input moved while the run was in flight. Three families of inputs are
watched, captured from the repository itself before the first worker
starts and re-read after the run ends:

- Index visibility markers. A `skip-worktree` or `assume-unchanged`
  entry makes git suppress the worktree comparison for that file, so a
  rewrite of it is invisible to every diff the measurement runs. A file that
  was marked before the run gets a stamp like a dirty one, and the stamp
  shows whether the run changed it. A marker that appears during the run is
  drift, and so is a marked entry that changed. An entry that has no file,
  before the run and after it, hides nothing as long as the entry stays the
  same. A sparse checkout has one for each file that it leaves out.
- Ignore-rule inputs beyond the tree. The untracked listing honours
  `$GIT_DIR/info/exclude` and the effective `core.excludesFile` (the
  configured file, or the XDG default when unset), so a rule appended
  to either during the run can hide untracked paths the run wrote.
  Each file is stamped without reading its contents: the stamp is size,
  modification time, mode and — on macOS and Linux — the status-change
  time, which a process cannot set back, so a same-size rewrite with a
  restored modification time is still drift there. The effective
  value is recorded; a moved stamp or a moved value is drift.
- In-tree `.gitignore` rule files. The untracked listing honours every
  `.gitignore` rule file git consults in the tree, so a rule appended
  to one during the run — or a new rule file created during the run,
  including one whose own rules exclude it — can hide untracked paths
  the run wrote. The rule files are enumerated with git's own listings
  (the tracked ones, the visible untracked ones, and the ignored ones
  outside an ignored directory, each restricted to `.gitignore` names in
  any letter case), never with a filesystem walk, and their set and local
  content identity are recorded: a rule file that appears, disappears, or
  changes content during the run is drift. git reads no rules in an
  ignored directory, so a rule file there, such as the one in a new
  virtual environment, is not watched.
  Content identity means the bytes — for a symlink, its target string
  — so a same-size rewrite with a restored modification time is still
  drift, while a write that leaves the bytes identical is not. This is
  a watch on the rule files git's own listings name, not a full audit
  of every ignore source git could read.

Any of these makes the measurement unavailable rather than clean — a
wrong "clean" is worse than an admitted "unavailable". Ordinary worker
activity never trips the watch: staging and committing change no trust
input, and ignore rules that already existed when the run started
applied equally to the pre-run and post-run passes.

Some settings make git overlook a change. With `core.trustctime=false` or
`core.checkStat=minimal` that is a rewrite that keeps the size and the modification
time, with `core.fileMode=false` a chmod, and with `core.symlinks=false` a link that
became a file with the same text. With `core.fsmonitor` it is any change that the
monitor does not report. The measurement overrules them, so it finds these
changes whatever the user or a worker configured. A file that differs from the
last commit only in this way before the run is dirty for it.

git decides what else is a change. When it converts a file on the way into the
repository, as with a `text` attribute, `core.autocrlf` or a content filter, a
difference that the conversion removes is no change, for example other line
endings. On a disk that ignores letter case, a plain `mv` that changes only the
case of a name is no change either. `git mv` is one.

The manifest covers the paths `git` tracks or would track. Ignore rules
exclude untracked paths only: an ignored path is outside both the manifest
and the write check when it is untracked — it cannot appear in `files`, it
does not count toward `totalFiles` or `undeclaredCount`, and a run that
wrote only ignored untracked paths reports a clean write verdict. A tracked
path is measured, and therefore checked, whether or not a rule matches it.
An untracked directory that the user of the run cannot read is outside both
too, because git skips it.
What is in a submodule is one more exclusion. Its files and the commit it is on
belong to another repository, so a change there is never a changed path and
never an undeclared write. The submodule itself is one path of this
workspace, and a run that changes it must declare it. A submodule that the
run adds, deletes, or puts back after it was missing is one entry with
`directory: true`. So is a nested repository that the run adds with
`git add`. A file or a link in the place of a submodule is a `modified`
entry, in which git counts the submodule as one deleted line.
A link is one path too, whatever it points to, and git does not look behind
it. When a run moves a directory and leaves a link in its place, the link is
`added` and the files that were in the directory are `deleted`. A file that a
run writes through a link is listed under its real path, and not at all when
that path is outside the repository.
An untracked nested repository presents differently: when outer
Git reports it as a single untracked path ending in `/` and
that path carries a `.git` marker, Pi Worker detects the marker through
a root-relative filesystem inspection using non-following metadata;
it does not recurse into the nested repository, enter its directory, or
run nested Git commands. Because Pi Worker cannot prove the absence of
inner-file changes without entering the nested repository, the change
manifest is omitted with `measurement failed` and the declared-writes
check skips with `change manifest unavailable` — it never reports a
clean write verdict for this repository. Paths that outer Git enumerates
file-by-file retain their existing measured behaviour regardless of
whether a `.git` marker sits among them; this failure-closed treatment
applies only to the collapsed form that outer Git exposes as one trailing-slash path.

The write check is additive and optional, so `schemaVersion` stays `1`.
Root `writes` is present exactly when the request carried a write
declaration: a caller who declared always gets an answer — a verdict or a
stated skip reason — and a caller who never declared gets no field at all.
Silence is never a clean check. The normal final `--writes` comparison
still pools declarations at run level. For a multi-task run where every
task declared disjoint writes and Git measurement is available, pi-worker
also monitors settled outputs: the monitor compares two identities per task
— the identities of that task's declared dirty outputs immediately after
that worker returns and again after all workers settle (not continuous
tracing) — and proven interference (final identity differs from settled
identity) is reported through the existing `writes.undeclared` /
`undeclaredCount` fields and the run exits 4 with outcome
`undeclared-writes`, even though the path was declared by its owner — no
JSON field or schema version changes. Identity covers
content/kind/executable state and relevant directory/nested-repository
shape; contents/hashes are never exposed. For a task that never started, the
identity from before the run takes the place of the settled one. Pi-worker
never restores or overwrites files to repair interference. When it cannot
measure the workspace after a task or at the end, for example because a task
left a nested repository, the run keeps its results. The change manifest is
then omitted with `measurement failed`, and the check skips unless the outputs
it could still compare prove interference.
Honest limits (still post-hoc, not a sandbox, not continuous tracing): a
foreign write fully made and reverted before the owner's settlement
snapshot is invisible; so is an interim post-settlement write restored to
the exact settled identity before the final snapshot — in that latter case
the owner's final output is intact, so the run is not accused despite the
interim interference. Final changes otherwise remain pooled, but this
post-settlement window now has narrow ownership evidence from disjoint
declarations. Cross-run writes can be attributed to whichever run measures
them, so pi-worker does not enforce a cross-run lock: callers must
serialize runs sharing a workspace or give them separate worktrees (e.g.
`--worktree`). Root `writes` carries either a
reason it could not run or the verdict, never both:

- `skipped`: present only when the check could not run, with the single
  reason `change manifest unavailable`, reached by the four manifest
  omissions above and by an absent manifest, which carries no `omitted`
  field to consult (the run had no git inspector): a dirty before-state
  is measured rather than skipped, so it never triggers the skip on its
  own — an unsafe or drifted trust state still omits the manifest with
  `measurement failed`, and the check then skips like any other. A
  declaration where
  some tasks declare and others do not is rejected before the run as a
  usage error, never reported as a skip; so is a run that declares more
  than 10 000 write paths in total. Both exit `2` and print no document.
  `skipped` is the only field then. Version 1.4.0 and older also print
  `undeclaredCount` with it, as a `0` that means nothing
- `undeclaredCount`: always present on a verdict; the true number of
  paths in `undeclared` — both final changed paths no task declared and
  task-owned output paths proven changed/added/erased after their owner
  settled — before the entry cap. A checked run that wrote nothing
  undeclared carries `0` rather than omitting the field
- `undeclared`: present only when at least one path was undeclared —
  either a final changed path no task declared or a task-owned output path
  proven changed/added/erased after its owner settled; each path is
  relative to the repository root; capped at 100 entries
- `truncated`: present and `true` only when the cap dropped entries

Leftover-process reporting is additive and optional, so `schemaVersion` stays
`1`. Root `leftoverProcesses` is present only when, at the end of the run,
pi-worker found live processes that still carry the run's marker. It is an
array sorted by `pid` ascending. pi-worker never ends, signals, or waits on
these processes. Each entry has:

- `pid`: always present
- `name`: the program name only, never its arguments; absent when unreadable

Every process a run starts inherits `PI_WORKER_RUN=<runId>` in its environment.
When the run ends, pi-worker looks only at processes created since its own
supervisor process (up to one second earlier, because in a container a creation
time can be off by that much). For each one, it only checks whether that exact
entry is present. Nothing else from the environment is kept, printed
or stored. Every live process that carries the marker is reported, including a
helper a tool keeps running by design, such as git's filesystem-monitor daemon
(`git fsmonitor--daemon`, reported as `git`) in a repository with
`core.fsmonitor` on; git starts it again when needed, so leaving or stopping it
is harmless. Absence does not mean nothing was left. A process is not seen
when:

- it was handed to a service manager (`launchctl`, `systemd-run`), a container
  runtime such as Docker, or a daemon that was already running (for example an
  existing pm2);
- it cleared or replaced its environment (`env -i`, or unsetting the variable);
- it is an Apple system program on macOS (such as `/bin/sleep` or `/bin/bash`),
  which does not expose its environment to other processes;
- it runs on an operating system other than macOS or Linux, where the check is
  not performed;
- it belongs to a pi-worker run started inside a worker, which replaces the
  marker with its own.

Thinking values are `off`, `minimal`, `low`, `medium`, `high`, `xhigh`, or
`max`.

## Durable skill receipt

The receipt requires these root fields:

- `schemaVersion`
- `installerVersion`
- `skillsVersion`
- `outcome`
- `targets`
- `affectedTargets`
- `recovery`

Outcome is `installed`, `blocked`, `skipped`, or `failed`. Every target has
`path`, `kind`, and non-empty `files`; kind is `canonical`, `symlink`, or
`copy`. Every file has a normalized relative POSIX `path` and 64-digit hex
`sha256`. Affected targets use the same shape and enum documented for skill
status. All three root collections and every affected target's recovery array
are non-null. `skillsVersion` is `none`. Versions up to 1.4.0 recorded there which
version of the `skills` package they used.

The reader validates the exact receipt field set, enum values, path forms,
hashes, array invariants, and schema version, and rejects trailing JSON.

Before an install changes anything, it writes the receipt of the complete
install to `skill-install.json.next` beside the receipt. Its last step moves that
file over the receipt. While the file is there, the install is running or was
interrupted, and `skill status` reports `failed`.
