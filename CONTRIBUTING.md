# Contributing

## Prerequisites

- Go using the language and toolchain versions declared in `go.mod` (Go 1.26 and toolchain Go 1.26.12).
- Node.js >=22.20.0 and npm.
- Pi 1.10.0 only when relevant to integration or dogfood testing.

## Workflow

Fork the repository and create a purpose-named branch such as `fix/...` or
`docs/...`. Make focused changes. Use English for code, comments,
documentation, and commit messages.

Run checks appropriate to the changed surface:

- `npm run verify` covers formatting (`gofmt`), vetting (`go vet ./...`), the Go suite with race detection (`go test -race -count=1 ./...`), the JavaScript suite (`npm test`), and the four project checks (`check:rules`, `check:notices`, `check:piversion`, `check:hygiene`).
- Focused per-check commands: `npm run check:gofmt`, `npm run check:govet`, `npm run check:gotest`, `npm run check:rules`, `npm run check:notices`, `npm run check:piversion`, and `npm run check:hygiene`.
- `npm run lint` checks the code rules below. The first run downloads and
  compiles its three tools, golangci-lint, deadcode and dupl. CI runs it in
  `go-linux` and `go-macos`, because the first two see only the Go files of the
  system they run on. It is not part of `verify`, because the release workflow
  runs `verify` in the job that may publish to npm, and the tools are
  third-party code.
- `check:hygiene` rule `H012` rejects model selectors (`provider/name-<number>`) in tracked files. Name test models `acme/m-1`, `acme/m-2`, and so on. If it flags something that is not a model, such as a branch name or a path, rephrase it or add its first segment to `SELECTOR_PREFIX_ALLOWLIST` in `npm/scripts/check-hygiene.mjs`; this exempts only two-segment tokens, `<prefix>/<name>`, and a token with more segments under that prefix is still rejected. Routed `acme` fixtures with more than two segments should keep a last segment without a hyphen and a number, like the existing `acme/upstream/model`.
- `verify` does not cover `go build ./...`, which CI runs, or `git diff --check`, which you run before every commit.
- git tells a hook, and the command of `git rebase --exec`, which repository to
  use. It does so with variables such as `GIT_DIR` and `GIT_INDEX_FILE`, and a
  test that kept them would change your repository. A Go package whose tests start
  git calls `gitenv.UnsetRepository` in its `TestMain`, and a JavaScript test
  uses `npm/test/git.mjs`. `npm test` and `check:gotest` set `GIT_INDEX_FILE` to
  a file that cannot exist, so that `git add` and `git commit` fail in a test
  that kept it.
- Install the pinned npm dependencies in the checkout before `npm test` with
  `npm ci --ignore-scripts`; never run the postinstall script or the launcher's
  `skill install` from the checkout, both install the skill into this machine's
  home directories. `npm test` checks that prerequisite first and stops with a
  named error instead of letting the skill suite hang on a missing
  `skills/bin/cli.mjs`.

The hygiene command is a narrow accidental-artifact gate, not a general secret scanner. Inspect staged changes before every commit.

Integration tests start workers that can execute `bash` with host-user
permissions in the current writable workspace; workers have no sandbox. Use a
trusted workspace and keep parallel file ownership disjoint.

Do not commit dist, npm/native, tgz files, credentials, Pi profiles, provider configuration, prompts, workspace contents, or generated local artifacts.

## Code rules

`npm run lint` checks these. The limits are in `.golangci.yml` and
`package.json`.

- A function body has at most 60 lines without its comments, at most 50
  statements, and a cognitive complexity of at most 20, which counts branches
  and how deep they are nested. A test function is held to the statements only,
  because a table makes a test long without making it hard to read.
- A file has at most 400 lines.
- A block of code exists once, in code and in tests. The check compares the
  syntax without the names, from 75 tokens on, which is usually 10 to 20 lines.
- No function is reachable only from tests. Packages that only tests import are
  exempt.
- An exception is a `//nolint:<linter> // <reason>` on the line it is for.
  Copies and test-only functions have none. A higher limit is a commit of its
  own that says why.

No tool checks these. Reviews do.

- **Make room before you add.** When a change does not fit the function, the file
  or the name it goes into, split that code first, in a commit of its own. That
  is part of the change, however small the change is.
- **Give each rule one owner.** A file format, a limit or a message lives in one
  package, and "Code Layout" in `ARCHITECTURE.md` says which. Look there before
  you write a helper.
- **Test a rule once, in the package that decides it.** Delete a test further
  away when it can only fail together with that one. The tests of `internal/cli`
  cover what the command line adds, which is parsing, output and exit codes.
- **Prove a fix with a row.** Add the failing case to the table that covers the
  rule. A new test function is for a new behaviour.
- **Pass dependencies in.** A test replaces a parameter or a field. No package
  variable exists for a test to change.
- **Comment the reason, in a sentence or two.** The code says what it does, and
  the commit message says how it came to be.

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

  CI downloads modules with `go mod download`, which fetches what the build
  needs and leaves `go.sum` as `go mod tidy` wrote it. Do not change it to
  `go mod download all`: that also restores pruned `go.sum` entries, and
  `tools/release` refuses to build a snapshot from a dirty tree
  (`working tree has uncommitted changes`).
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
  internal/skillinstall/agents.json`. The counts are not to be guessed: the
  generator prints the measured values in its
  `rule count mismatch (agents=…, global=…, no-global=…)` error, and those are
  what gets written. If the `engines.node` derivation assertion in
  `npm/test/hygiene.test.mjs` goes red, the package's Node floor has moved with
  the dependency: read the new floor from the installed `skills` package and
  write the same number in `package.json`, `README.md`, `docs/usage.md`,
  `docs/releasing.md`, and the literal in `npm/test/readme.test.mjs`.
- Linters: `check:lint`, `check:deadcode` and `check:copies` name their
  versions in `package.json`, where Dependabot does not look. Raise them by
  hand, and fix what the new version reports in the same pull request.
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
