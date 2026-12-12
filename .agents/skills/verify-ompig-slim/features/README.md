# ompig-slim verification feature map

This directory is the maintained source for verifying the user-facing behavior of ompig-slim. Read the index before driving the app, then use the matching feature file as the recipe. The parent skill (`../SKILL.md`) owns Launch/Doctor/Cleanup; this map owns the per-feature journeys.

## Baseline preconditions

- Build once from the repository root: `make build` → `./bin/ompig-slim`.
- Run the Doctor check in `../SKILL.md` (`--version`, `version`, `--help`, `python3 --version`) and require success before driving.
- Every harness creates its own temporary profile (`tempfile.TemporaryDirectory`, prefixes `omp-model-menu-`, `ompig-quit-`, `ompig-subagent-ui-`, `omp-interrupt-*`, `ompig-durable-*`) with `HOME`/`PIG_HOME`/`PI_HOME` pointed at it, `PI_OFFLINE=1`, and the faux provider (`PIG_TEST_FAUX=1`) or a loopback fixture where the scenario allows. No provider login or external network is required.
- Never drive the operator's real `~/.pi` profile, and never share one profile/temp state directory between two concurrent drives.
- Ready means usable: wait for the observable readiness marker (`interactive-ready` for the model-menu harness; each other harness waits for its own visible markers) — never drive on a fixed sleep or a bare "process started".

## Driving conventions

- Start every recipe from the baseline state unless its preconditions say otherwise.
- Drive the real binary through a PTY (interactive features) or real CLI flags/stdin (headless/durable features). Do not replace the user path with internal Go calls or test-only endpoints.
- Treat every command in a feature file as literal. Keep quoted names and flags unchanged.
- Keep draining the PTY master while waiting for the child to exit; never use a bare `process.wait()` after the final key.
- Wait for asserted content itself (against the accumulated capture when it can arrive in the same read as its marker), not a one-shot membership check.

## Proof and skip reporting

- Capture the user action and the resulting state, not only the final screen.
- PTY proof includes the harness PASS lines and, where asserted, the persisted file it checks (`settings.json`, events file, status document).
- CLI proof includes the exact command, stdout/stderr, and exit code.
- Mutation proof includes a read-only second view of the stored value (e.g. re-read `settings.json` while the app is still running).
- Record the feature file and entry point used with every artifact; store artifacts under `../evidence/<feature>.txt`.
- Report an unreachable path with the attempted command and the unmet precondition. Do not report a skipped entry point as verified through a different path.
- A journey whose precondition the harness fixture lacks is a failed journey: record the reason under that feature's `Gotchas`, never weaken the journey to make it pass.

## Feature entry contract

Each feature file starts with an H1 title and one paragraph describing the user-visible behavior. It then uses exactly four H2 sections in this order.

1. `Sub-features` lists short IDs with one line for each behavior.
2. `How to get to it (user POV)` lists every user entry point.
3. `Driving it with <harness>` starts with `Preconditions:` and uses labeled bullets that pair each user action with an exact command and observable result.
4. `Gotchas` lists traps that can waste or invalidate a verification run.

Keep implementation details out of the map. Name only user paths, stable handles (markers, menu titles, settings keys), required state, commands, and observable proof.

## Features

- [Model management](./model-management.md) covers `/model` Roles, cycle-order edits, the Alt+P session picker, and confirmed custom-role deletion.
- [Custom agent roles](./custom-agent-roles.md) covers role-specific root and child system prompts, Ctrl+P role switching, and Shift+S subagent visibility.
- [Subagents](./subagents.md) covers live child rows in the tree/footer, thinking text, and the Agent Hub.
- [Quit summary](./quit-summary.md) covers the post-teardown logo and session totals after `/quit`.
- [Headless modes](./headless-modes.md) covers `-p` text, `--mode json` JSONL, and `--mode rpc`.
- [Background tasks](./background-tasks.md) covers `run_in_background`, completion wakeups, task control, the combined work tree, the Jobs hub, and print-mode settlement.
- [Durable execution](./durable-execution.md) covers `durable run/status/resume`, the events file, and crash recovery.
- [Interrupt and steering gestures](./interrupt-gesture.md) covers double-Escape and Ctrl+C interruption plus Alt+M steering while a run is active.
