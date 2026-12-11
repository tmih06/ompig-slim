# AGENTS.md

Repository-wide guidance for working on `ompig-slim`.

## Project context

`ompig-slim` is a native Go coding agent built on the vendored PiG runtime,
with selected features from `omp`. It is a personal project, not an official
PiG, Pi, or `omp` release. The executable supports interactive TUI, print,
JSONL, RPC, and opt-in durable headless modes. A separate broker binary stores
synchronized profiles and credentials. Inference and ordinary tools stay on
the client.

The module targets Go 1.27.5 and depends on PiG v0.7.0. The maintained PiG
source is checked in under `vendor/github.com/MichaelKinsy/PiG`. Treat that
tree as source, not disposable generated output. Project behavior may live in
the root package, `internal/`, `prompts/`, or the vendored runtime. Read the
implementation and its tests before adding a parallel solution.

Important product boundaries are the following.

- Keep the native core small. Prefer an existing PiG extension or skill when it
  provides the needed behavior. Change runtime code when the behavior belongs
  in the executable or requires a runtime patch.
- Preserve Pi and PiG compatible profile and session paths unless an explicit
  migration is part of the change. User state commonly lives under
  `~/.pi/agent` and `.pi` in a project.
- Codemode and native tools run with the user's OS permissions. They are not a
  security sandbox.
- Do not read, copy, log, or commit credentials, profile databases, tokens, or
  other private user state. Tests must use temporary directories and fixtures.

## Repository map

- `cmd/ompig-slim/` owns executable registration, startup, broker setup, durable
  dispatch, and delegation to the PiG CLI.
- `internal/` contains project-owned agent state, broker, durable workdesk,
  loop guard, goals, self-update, and related integrations.
- `cmd/ompig-slim-broker/` contains the broker executable entry point.
- `vendor/github.com/MichaelKinsy/PiG/` contains the PiG runtime and maintained
  local patches. Inspect it for inherited CLI, model, tool, session, and TUI
  behavior.
- `prompts/system.md` is the embedded base system prompt. Edit the Markdown,
  not Go source, when changing prompt prose.
- `scripts/` contains dependency bootstrap, checks, builds, release tooling,
  smoke tests, and installer tests.
- `docs/` contains durable behavior, broker contracts, model roles, tools,
  benchmarks, and other technical documentation.
- `themes/` contains profile theme palettes.
- `config/` contains the golangci-lint, semgrep, gitleaks, and git-hook
  configuration for the quality gate.
- `docker/` contains the broker and workspace Dockerfiles; `.github/` also holds
  `CONTRIBUTING.md` and `SECURITY.md`.
- `Makefile` contains the canonical developer commands.
- `README.md` is user-facing. `CONTRIBUTING.md` contains contributor and
  dependency rules. `SECURITY.md` contains security-reporting guidance.

## How to work in this project

1. Read the relevant README, documentation, implementation, and tests before
   changing behavior. Search the vendored PiG tree too.
2. State the user-visible outcome and the boundary that owns it before coding.
   For stateful or branching work, define the data shape and invariants first.
3. Keep one change focused on one behavior. Reuse the existing owner of that
   behavior instead of adding duplicate helpers, state, formats, or settings.
4. For a bug, reproduce the failure before changing code. Trace it to the first
   wrong decision, then fix that cause rather than adding a guard at the place
   where the symptom appears.
5. Add or update a regression test for bug fixes and boundary behavior. Drive
   tests through the user's or caller's interface and assert observable
   behavior, not private call order or helper structure.
6. Use the Makefile targets rather than ad-hoc Go commands. Run the narrowest
   relevant check after each coherent change, then broaden validation.
7. Preserve unrelated local and vendored changes. Review `git status` and the
   exact diff before staging. Stage explicit paths and never force-push.
8. Update user-facing README text and durable technical docs when behavior or
   contracts change. Keep comments and documentation synchronized with code.

### Boundaries and state

Validate and parse external data at the boundary. This includes CLI arguments,
configuration, environment variables, network payloads, RPC messages, database
rows, and serialized files. Convert it to typed domain data once, then trust
the type inside the system. Keep business logic independent of framework and
transport code when the separation is useful.

Operations that can be retried, restarted, or resumed must converge to the same
state after repeated execution. Ask what happens after a crash at each step.
Use atomic writes, ownership, locks, or compare-and-swap when concurrent actors
really share state. Prefer separate write targets when they do not need to share
one mutable object.

### Skills and user-facing verification

Use the repository's skills when they match the work. Read the relevant
`SKILL.md` before following it rather than inventing a weaker process.

- Use `.agents/skills/verify-ompig-slim/SKILL.md` after changing the TUI,
  startup, model roles, or durable user flows. It drives the real binary in an
  isolated PTY and records observable evidence.
- Use the project's verification helpers and `make smoke` for runtime behavior.
  Do not treat compilation, a unit test of an internal helper, or a final
  terminal frame as proof of a user flow.
- For changes that cross function or subsystem boundaries, design the data
  shape and ownership before implementation. Keep the shell thin and the
  domain logic testable.
- For a multi-step migration or sweep, make each unit verifiable before moving
  to the next. Do not build further on a failing intermediate state.

### Common commands

```sh
make check                 # Go tests and vet
make race                  # tests with the race detector
make build                 # build bin/ompig-slim
make smoke                 # build and run PTY and codemode smoke scenarios
make test-install          # installer tests against a loopback server
make test-self-update      # update and upgrade behavior against a built binary
make test-broker-container # broker image and client integration; needs Docker
make test-broker-cluster   # multi-client broker integration; needs Docker
```

CI also checks scripts, release archives, notices, secrets, and Linux and
macOS build behavior. Cross-compilation does not prove runtime behavior on a
platform that was not executed.

### Dependencies and vendored code

`go.mod`, `go.sum`, and `vendor/modules.txt` are the dependency records.
`make deps` restores unmodified dependencies while preserving the maintained
PiG tree and license notices. Do not run `go mod vendor`, because it can erase
maintained PiG patches. Do not run dependency restores concurrently in one
checkout.

If a PiG upgrade is necessary, inspect the upstream diff and deliberately port
local changes. Do not replace the vendor tree blindly. Keep dependency updates
separate from unrelated behavior changes.

### Durable and broker changes

Treat `docs/durable.md` and `docs/remote-broker.md` as the canonical contracts
for those subsystems. Preserve crash recovery, locking, credential ownership,
profile synchronization, and failure semantics described there. Do not claim
exactly-once external effects or silently fall back to a local credential vault
without an explicit contract and tests. Broker tests must use isolated data and
must verify that secrets do not appear in logs or snapshots.

## Engineering principles

- **Prefer deletion.** Remove dead paths before adding abstractions. Add a
  layer, hook, parameter, or compatibility path only for a current requirement.
- **Keep the data model explicit.** Make illegal states hard to represent. Put
  shared invariants in types, tables, registries, or state machines instead of
  repeating conditionals across callers.
- **Fix causes, not symptoms.** A guard is a fix only when the state it handles
  is valid. Otherwise find what produced the invalid state.
- **Keep one source of truth.** Consolidate repeated decisions and derive
  dependent values from authoritative state.
- **Minimize reader load.** Collapse one-caller wrappers, avoid hidden mutable
  state, and keep a boundary meaningful enough to hide real decisions.
- **Preserve compatibility deliberately.** Keep established paths, formats,
  flags, and workflows unless the change includes a migration and its checks.
- **Make security part of correctness.** Minimize secret exposure, validate
  trust boundaries, and report errors without credentials.
- **Prove the real artifact.** Read the resulting file, run the built binary,
  or inspect the persisted state. Do not claim success from compilation or an
  indirect proxy.
- **Keep comments rare and useful.** Write a comment only for a non-obvious
  reason, contract, invariant, ownership rule, or concurrency constraint that
  the code cannot express. Do not narrate steps or restate syntax.
- **Encode recurring lessons.** When a rule needs repeating, prefer a test,
  type, lint, metadata flag, runtime check, or script over another paragraph
  of instructions.

## Quality gate

Every change must pass the gate before it is done. It is one command:

```sh
make hooks       # configure git core.hooksPath=config/githooks (also auto-wired by make build/check/gate)
make gate        # full gate: build, lint(new code), vet, slop, diff, ratchet,
                 # tests -race -shuffle, govulncheck, manifest drift
make gate-quick  # cheap subset run by config/githooks/pre-commit (build, lint, vet, slop, diff, ratchet)
```

Run a single linter when iterating:

```sh
golangci-lint run -c config/golangci.yml --new-from-rev=origin/main ./...   # lint only new/changed code
golangci-lint run -c config/golangci.yml ./internal/broker/                  # one package
semgrep --config config/semgrep/slop.yml path/to/file.go    # slop rules on one file
python3 scripts/quality/semgrep-diff.py --base origin/main
python3 scripts/quality/ratchet.py lint.json          # per-rule debt ratchet
```

### Gate rules

**Never bypass the gate.** Never add `//nolint`, `t.Skip`, or a disabled rule
to make it pass. Never edit `config/` (lint, semgrep, gitleaks, hooks), `scripts/quality/`,
`.github/workflows/`, `docs/quality-baseline.*`, `CODEOWNERS`, or
this file to loosen a check on your own initiative. If a rule seems wrong, stop
and ask a human; do not weaken the gate.

New and changed code is gated strictly; existing debt lives in
`docs/quality-baseline.json` and may only shrink (`scripts/quality/ratchet.py`).

### Conventions (measured in docs/quality-discovery.md)

- **Errors**: return `fmt.Errorf("context: %w", err)`; `errors.New` for
  sentinels; `errors.Is`/`As` at boundaries; `errors.Join` for cleanup. See
  `internal/workdesk/workdesk.go`.
- **Logging/diagnostics**: write to an explicit `io.Writer`
  (`fmt.Fprintln(os.Stderr, …)`), never a logger or `fmt.Print*`. See
  `internal/broker/migrate.go`.
- **Context**: `context.Context` is the first parameter. `context.Background()`
  only at process root or in cleanup after a cancelled ctx; derive children
  with `WithCancel`/`WithTimeout`. See `internal/broker/client.go`.
- **Private state**: all credential/profile filesystem writes go through
  `internal/privatefs` (`EnsurePrivateDir`, `RestrictFile`, `SyncDir`).
- **Concurrency**: channels + `sync.WaitGroup` + `signal.NotifyContext`; no
  errgroup. Every `go func` has a ctx/done contract. See `cmd/ompig-slim/main.go`.
- **Tests**: stdlib `testing` only — no testify. `t.TempDir`, `httptest`,
  fixture credentials, `t.Helper` in helpers. Platform splits via
  `//go:build` + `_unix.go`/`_windows.go`.
- **Imports**: `main`/`cmd` → `internal/*` + `prompts` + PiG; `internal/*`
  may import PiG and siblings, never `main`.

### Root-cause fixes must leave a guardrail
Whenever you fix a bug or defect by finding its root cause, you MUST also
prevent the same class of problem from recurring, in the same PR. Attempt
mechanism before prose, in this order:

1. **Mechanical enforcement**: a new or tightened golangci-lint setting, a
   Semgrep rule (with positive and negative fixtures), a forbidigo/depguard
   entry, a gate or diff check, or a regression test that fails without the
   fix.
2. **A written rule** in the "Learned rules" section below only when the
   remaining decision genuinely needs human judgment. Say what was considered
   and why mechanism cannot decide it.

Prose that agents can skim is not enforcement. A written rule must state a
concrete trigger in `Enforced by` — for example "manual when deleting or
renaming a repository path" — rather than an unqualified "manual". When a
rule becomes fully mechanical, compress it to its enforcement surface or
remove it; prune stale, duplicate, vague, or uncheckable rules instead of
letting instructional junk accumulate.

Every entry in "Learned rules" must follow this format, be specific and
testable, and be checked for duplicates first (merge with or sharpen an
existing rule instead of adding near-copies):

- **Rule**: one imperative sentence.
- **Why**: the incident or bug that caused it (PR, commit, or issue link).
- **Enforced by**: the lint rule, Semgrep id, gate check, or test name; for a
  judgment-only residue, the concrete manual trigger and the reason mechanism
  cannot decide it.

A fix PR that adds no guardrail must say why in its description (for example,
"one-off typo, no recurring class"). Do not add vague rules like "be careful
with errors". If a rule can't be made specific enough to check, don't add it.

### Learned rules

- **Rule**: Keep interactive dock regions constant-height for periodically
  updating status text; write the text into an always-rendered row instead of
  adding or removing a mounted row.
  **Why**: the idle-compaction countdown's toggling row shifted the status
  dock on pure idle repaint and left a stale `N subagents · N working` line
  painted on screen (`#143`, fullscreen `smoke-test-subagent-ui`).
  **Enforced by**: `scripts/smoke-test-subagent-ui.py` (fullscreen wait_gone)
  and `scripts/smoke-test-compaction-info.py` for those surfaces; manual when
  adding any other periodically updating TUI status row because static checks
  cannot decide whether a semantic row is content or layout movement.

- **Rule**: Record every PR's change with `vhs` (Before on the base branch and
  After on the branch whenever the same tape can drive both), attach the
  recordings to the PR with `gh --attach`, and keep the PR glanceable; never
  commit recording media (`.gif`/`.mp4`/`.webm`/`.mov`) to the repo.
  **Why**: reviewers judge terminal changes from prose and final frames; a
  labelled before/after recording shows the actual user path, and committed
  media bloats the repo forever (user directive, 2026-12-11).
  **Enforced by**: `scripts/quality/diff-check.py` rejects committed recording
  media, `.gitignore` recording-media patterns, and
  `.agents/skills/pr/helpers/record-pr-demo.sh` refuses in-repo media output;
  manual when opening or updating a PR for the recording and glanceable-body
  workflow because the gate cannot decide whether the attached recording
  proves the change.

- **Rule**: In a test that kills a host while its tool runs, wait for the
  tool's external completion effect before the test returns.
  **Why**: the orphaned shell held its temporary directory and Windows failed
  the cleanup (PR #161 CI run 47187755675).
  **Enforced by**: `TestKillMidTurnKeepsEveryEvent` for the originating
  regression; manual when writing any other kill-while-tool-runs test because
  a checker cannot know which external effect proves an arbitrary tool
  finished.

- **Rule**: When deleting, moving, or renaming a file, update every reference
  to the old path in the same change and keep every internal relative link
  resolvable in-repo; targets that exist only upstream of the vendored PiG
  tree get pinned `blob/v0.7.0`/`raw/v0.7.0` URLs, never relative links, and
  historical records (vendored CHANGELOG) stay unchanged.
  **Why**: `CONTEXT.md` was deleted in #72 but references survived in the
  release skill and both CI cache filters, `main.go` moved without its
  research-doc link following, and vendored PiG docs linked at non-vendored
  `docs/`/`test/` paths (0.3.1 pre-release link cleanup).
  **Enforced by**: `scripts/quality/diff-check.py` stale-reference scanning
  for deleted and renamed paths plus `scripts/quality/link-check.py` internal
  relative-link resolution; manual before release for upstream-only targets
  because their existence is outside this repository.

Maintenance: when a learned rule becomes mechanically enforced, update its
"Enforced by" and remove prose that no longer carries a human decision. Prune
rules that no longer apply. Keep this file scannable — if it grows past ~200
lines, move detail to `docs/rules/` and link it.

## Commits

Use Conventional Commits for every commit.

```text
<type>[optional scope]: <subject>

<body>

[optional footer]
```

Allowed types are `feat`, `fix`, `refactor`, `perf`, `test`, `docs`, `build`,
`ci`, `chore`, `style`, and `revert`. Write an imperative subject of at most
72 characters without a trailing period. The body is required. Explain why the
change exists, what changed, the approach and trade-offs, and anything a
reviewer needs. Wrap text at 72 columns. Use footers for issue references
(`Refs: #123`, `Closes: #123`). Document breaking changes with a `BREAKING
CHANGE:` footer. Before committing, reread the staged diff and ensure the
message describes exactly what is staged.
