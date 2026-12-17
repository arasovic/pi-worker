# Contributing

## Prerequisites

- Go using the language and toolchain versions declared in `go.mod` (Go 1.26 and toolchain Go 1.26.1).
- Node.js >=22.20.0 and npm.
- Pi 1.10.0 only when relevant to integration or dogfood testing.

## Workflow

Fork the repository and create a purpose-named branch such as `fix/...` or
`docs/...`. Make focused changes. Use English for code, comments,
documentation, and commit messages.

Run checks appropriate to the changed surface:

- `npm run verify` covers formatting (`gofmt`), vetting (`go vet ./...`), the Go suite with race detection (`go test -race -count=1 ./...`), the JavaScript suite (`npm test`), and the four project checks (`check:rules`, `check:notices`, `check:piversion`, `check:hygiene`).
- Focused per-check commands: `npm run check:gofmt`, `npm run check:govet`, `npm run check:gotest`, `npm run check:rules`, `npm run check:notices`, `npm run check:piversion`, and `npm run check:hygiene`.
- `check:hygiene` rule `H012` rejects model selectors (`provider/name-<number>`) in tracked files. Name test models `acme/m-1`, `acme/m-2`, and so on. If it flags something that is not a model, such as a branch name or a path, rephrase it or add its first segment to `SELECTOR_PREFIX_ALLOWLIST` in `npm/scripts/check-hygiene.mjs`; this exempts only two-segment tokens, `<prefix>/<name>`, and a token with more segments under that prefix is still rejected. Routed `acme` fixtures with more than two segments should keep a last segment without a hyphen and a number, like the existing `acme/upstream/model`.
- `verify` does not cover `go build ./...`, which CI runs, or `git diff --check`, which you run before every commit.
- Install the pinned npm dependencies in the checkout before `npm test` with
  `npm ci --ignore-scripts`; never run the postinstall script locally, it
  installs the skill into this machine's home directories. `npm test` checks
  that prerequisite first and stops with a named error instead of letting the
  skill suite hang on a missing `skills/bin/cli.mjs`.

The hygiene command is a narrow accidental-artifact gate, not a general secret scanner. Inspect staged changes before every commit.

Integration tests start workers that can execute `bash` with host-user
permissions in the current writable workspace; workers have no sandbox. Use a
trusted workspace and keep parallel file ownership disjoint.

Do not commit dist, npm/native, tgz files, credentials, Pi profiles, provider configuration, prompts, workspace contents, or generated local artifacts.

## Live Pi probe

The `livepiprobe` package proves that Pi's own built-in tools resolve relative
paths inside the workspace Pi Worker selected rather than the caller's inherited
working directory. It needs a real Pi binary at the pinned version and a real
authenticated model, so it never runs in CI. Set `PI_WORKER_LIVE_MODEL` to an
exact model selector before running it: there is no default and no fallback —
unset means the probe reports skipped, never passed.

Two npm scripts cover it:

- `npm run check:govet-livepi` compiles the tag-gated probe with
  `go vet -tags livepi ./...`. It is part of `verify`, needs no credentials, and
  runs no probe.
- `npm run check:livepiprobe` runs the probe itself. It calls a paid model and
  costs money; because it sets `PI_WORKER_LIVE_REQUIRED=1`, a host that is not
  ready fails the command instead of reporting it as skipped-and-passing.

Any pull request that bumps the pinned Pi version must run the probe once and
paste its output into the pull request.

## Dependency updates

Every dependency is also pinned somewhere the version resolver does not reach,
so a Dependabot pull request lands red by design and needs one companion commit
on its own branch:

- Go modules: THIRD_PARTY_NOTICES takes each module's version from the go
  build, so a version bump needs no source edit: run
  `go run ./tools/notices --write THIRD_PARTY_NOTICES` and commit the result.
  `npm run check:notices` fails until you do. `fixedInventory` in
  `internal/releasenotice/notices.go` lists modules, their release targets and
  license files. Edit it only when the module set changes: a new module, a
  removed one, or a license file that moved.
  `TestInventoryMatchesTargetDependencyUnion` compares it against the real
  module graph for every release target, so a bump that pulls in a new
  transitive module fails there until it is added. A `replace` directive for an
  inventoried module must keep the same module path and name a version; the
  notice tool refuses other replacements.

  After changing modules, run `go mod download all` and commit any resulting
  `go.sum` change. `go mod tidy` alone is not sufficient: the
  `release-snapshot` job runs `go mod download all` on a clean checkout, which
  re-adds `go.sum` entries that `go mod tidy` pruned, and `tools/release`
  refuses to build a snapshot from a dirty tree. That job fails with
  `working tree has uncommitted changes`.
- GitHub Actions: the workflows pin each action to a full commit SHA with
  its release as a trailing comment; Dependabot's `github-actions`
  updates move both together. The companion change updates `ACTION_PINS`
  in `npm/test/hygiene.test.mjs` after reading the action's release
  notes, because these pins guard the publication path.
- `skills`: the pin is declared twice — `PINNED_SKILLS_VERSION` in
  `npm/lib/skill-rules.mjs` (JavaScript) and `PinnedSkillsVersion` in
  `internal/skillinstall/receipt.go` (Go) — and a Dependabot bump of the npm
  dependency lands red until both move together. The companion commit updates
  the two constants, writes the measured
  `EXPECTED_AGENT_COUNT`, `EXPECTED_GLOBAL_TARGET_COUNT`, and
  `EXPECTED_NO_GLOBAL_TARGET_COUNT` in `npm/lib/skill-rules.mjs`, updates the
  `skills@…` prose in `README.md` and `docs/usage.md`, and regenerates the
  bundle with `node npm/scripts/extract-skills-rules.mjs --write
  npm/generated/skills-rules.json`. The counts are not to be guessed: the
  generator prints the measured values in its
  `rule count mismatch (agents=…, global=…, no-global=…)` error, and those are
  what gets written. If the `engines.node` derivation assertion in
  `npm/test/hygiene.test.mjs` goes red, the package's Node floor has moved with
  the dependency: read the new floor from the installed `skills` package and
  write the same number in `package.json`, `README.md`, `docs/usage.md`,
  `docs/releasing.md`, and the literal in `npm/test/readme.test.mjs`.
- Pi: the pin lives in `compat/pi/package.json`, which Dependabot watches
  weekly. The coupled artifacts are `internal/piversion/version.go` and the
  prose mentions, and `npm run check:piversion` is what goes red. The
  companion commit is not just running `--write`: `VerifiedVersion` claims a
  version was verified, and a bot bumping the pin verifies nothing. Exercise
  the new Pi release and re-probe the surface first, then run
  `go run ./tools/piversion --write`. Running `--write` on its own converts
  an unverified bump into a false claim of verification.
  `docs/pi-cli-surface.md` is deliberately not rewritten by the tool: it
  records what was actually observed when the surface was probed, not claims
  about the current pin, and rewriting it would falsify history.

The red run is the intended signal, not a failure to work around. Do not relax
a check to make the update merge.

Security reports follow SECURITY.md, not public issues.
