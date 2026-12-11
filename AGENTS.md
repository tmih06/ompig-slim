# AGENTS.md

Canonical agent guidance for `ompig-slim`. Keep this file terse; read linked
contracts only when working in their area.

## Project context

`ompig-slim` is a personal Go coding agent on the vendored PiG runtime, not an
official PiG, Pi, or `omp` release. It supports interactive TUI, print, JSONL,
RPC, and durable headless modes. The broker stores synchronized profiles and
credentials; inference and ordinary tools stay on the client.

- Keep the native core small: prefer a PiG extension or skill unless behavior
  belongs in the executable or requires a runtime patch.
- Preserve Pi/PiG profile and session paths unless explicitly migrating them.
- Codemode and native tools inherit the user's OS permissions; they are not a
  sandbox.
- Never read, copy, log, or commit credentials, profile databases, tokens, or
  private user state. Tests use temporary directories and fixtures.

## Repository map

`cmd/ompig-slim/` starts the executable; `cmd/ompig-slim-broker/` starts the
broker. `internal/` owns project state and integrations. Maintained PiG source
and local patches live in `vendor/github.com/MichaelKinsy/PiG/`; inspect them
for inherited behavior. `prompts/system.md` is the embedded prompt, `scripts/`
owns tooling, `docs/` owns technical contracts, `config/` owns gate config, and
`Makefile` owns canonical commands. `.github/CONTRIBUTING.md` has contributor,
dependency, and release detail.

## Work rules

1. Read the relevant docs, code, tests, and PiG implementation first. Name the
   user-visible outcome and owning boundary before coding.
2. Keep one change focused; reuse the existing owner instead of duplicating
   helpers, state, formats, or settings.
3. Reproduce bugs, then fix the first wrong decision rather than the symptom.
4. Add regression coverage at the user/caller boundary and assert observable
   behavior.
5. Use Makefile targets, validate narrowly first, then run the gate.
6. Preserve unrelated changes; review the exact diff, stage explicit paths, and
   never force-push.
7. Update user-facing and contract docs when behavior changes.

Parse external input once at the boundary, then use typed domain data. Retried
or resumed operations must converge after crashes; use atomic writes,
ownership, locks, or compare-and-swap for genuinely shared state.

Prefer deletion, explicit data models, one source of truth, low reader load,
and proof of the real artifact. Comment only non-obvious contracts, invariants,
ownership, or concurrency constraints.

## Verification and commands

Use matching repository skills after reading their `SKILL.md`. Use
`.agents/skills/verify-ompig-slim/SKILL.md` after changing TUI, startup, model
roles, or durable user flows. Compilation, helper tests, or a final frame are
not proof of a user flow.

```sh
make check      # Go tests and vet
make race       # race detector
make build      # build bin/ompig-slim
make smoke      # PTY and codemode smoke scenarios
make gate       # full quality gate
make gate-quick # pre-commit subset
```

Installer, self-update, broker container, and broker cluster targets exist for
those areas; inspect `Makefile` before use. CI covers scripts, release
archives, secrets, and Linux/macOS/Windows behavior. Cross-compilation is not
runtime proof.

## Dependencies and subsystem contracts

`go.mod`, `go.sum`, and `vendor/modules.txt` are the dependency records.
`make deps` restores disposable dependencies while preserving maintained PiG
patches. Never run `go mod vendor`, never replace the PiG vendor tree blindly,
and never run concurrent dependency restores in one checkout.

`docs/durable.md` and `docs/remote-broker.md` are canonical. Preserve crash
recovery, locking, credential ownership, synchronization, and failure
semantics. Do not claim exactly-once external effects or silently fall back to
a local credential vault without an explicit contract and tests.

## Quality gate

Run `make gate` before declaring work done. `make hooks` configures the
pre-commit hook; `make gate-quick` is its subset.

**Never bypass the gate.** Never add `//nolint`, `t.Skip`, or a disabled rule
to make it pass. Never edit `config/`, `scripts/quality/`,
`.github/workflows/`, `docs/quality-baseline.*`, `CODEOWNERS`, or this file to
loosen a check on your own initiative. If a rule seems wrong, stop and ask a
human; do not weaken the gate.

New and changed code is gated strictly; existing debt in
`docs/quality-baseline.json` may only shrink. Measured conventions and examples
live in `docs/quality-discovery.md`.

### Root-cause fixes must leave a guardrail

A root-cause fix must prevent its class of problem in the same PR. Attempt
mechanism before prose: tighten lint, Semgrep (with positive and negative
fixtures), forbidigo/depguard, a gate/diff check, or a regression test first.
Add a written rule only for genuine judgment residue, stating what mechanism
cannot decide.

Written rules need a concrete trigger in `Enforced by`, not an unqualified
"manual". Remove or compress rules once fully mechanical; prune stale,
duplicate, vague, or uncheckable rules. Use this format and merge duplicates:

- **Rule**: one imperative sentence.
- **Why**: the incident or bug that caused it (PR, commit, or issue link).
- **Enforced by**: the mechanical surface, or the manual trigger plus what a
  checker cannot decide.

A fix PR with no guardrail must say why (for example, "one-off typo").

### Learned rules

- **Rule**: Keep interactive dock regions constant-height for periodically
  updating status text; mutate an always-rendered row instead of mounting or
  unmounting rows.
  **Why**: the idle-compaction countdown shifted the dock and left stale
  subagent text (`#143`).
  **Enforced by**: `smoke-test-subagent-ui.py` and
  `smoke-test-compaction-info.py` for those surfaces; manual when adding
  another periodic TUI status row because static checks cannot distinguish
  semantic content from layout movement.

- **Rule**: Record every PR's change with Before/After `vhs` when one tape can
  drive both, attach it, keep the body glanceable, and never commit
  `.gif`/`.mp4`/`.webm`/`.mov` media.
  **Why**: terminal changes need observable evidence; committed media bloats
  the repository (user directive, 2026-12-11).
  **Enforced by**: `diff-check.py` rejects committed media and the PR helper
  refuses in-repo output; manual when opening or updating a PR because the
  gate cannot decide whether a recording proves the change.

- **Rule**: In a test that kills a host while its tool runs, wait for the
  tool's external completion effect before returning.
  **Why**: an orphaned shell held its temporary directory and Windows cleanup
  failed (PR #161 CI run 47187755675).
  **Enforced by**: `TestKillMidTurnKeepsEveryEvent` for the originating case;
  manual for new kill-while-tool-runs tests because a checker cannot know
  which external effect proves an arbitrary tool finished.

- **Rule**: When deleting, moving, or renaming a file, update references and
  keep internal relative links resolvable; pin upstream-only PiG targets with
  `blob/v0.7.0`/`raw/v0.7.0` URLs and leave historical records unchanged.
  **Why**: stale references survived file deletion and moves in #72, the
  `main.go` move, and vendored PiG link cleanup.
  **Enforced by**: `diff-check.py` stale-reference scanning and `link-check.py`
  relative-link resolution; manual before release for upstream-only targets
  because their existence is outside this repository.

- **Rule**: Give provider fixture models explicit `ModelMetadata` when catalog
  capabilities are not the behavior under test.
  **Why**: the Codex transport race test parsed the full model catalog inside
  its stream deadline and timed out under loaded macOS CI (#198).
  **Enforced by**: `TestOMPCodexFreeTokenTransports` for the originating case;
  manual for new provider fixtures because a checker cannot know whether the
  catalog lookup is behavior under test.

Maintenance: remove prose that no longer carries a human decision. If this
file grows past ~200 lines, move detail to `docs/rules/` and link it.

## Commits

Use Conventional Commits: `<type>[optional scope]: <imperative subject>` with
type `feat`, `fix`, `refactor`, `perf`, `test`, `docs`, `build`, `ci`,
`chore`, `style`, or `revert` and a subject of at most 72 characters. The
body is required; wrap it at 72 columns and explain why, what changed,
approach, trade-offs, and risk. Use `Refs: #123` or `Closes: #123` and
`BREAKING CHANGE:` footers when applicable. Before committing, reread the
staged diff and ensure the message describes exactly what is staged.
