---
name: verify-ompig-slim
description: Verify ompig-slim's Go TUI and headless user flows with isolated PTY smoke runs; use after changes to interactive menus, model roles, startup, durable execution, subagents, quit, or interrupt keys.
---

# Verify ompig-slim

## Surface

The primary user surface is the native Go terminal UI (`make build`, then
`./bin/ompig-slim` in a terminal). Secondary surfaces: headless text/JSON/RPC
(`-p`, `--mode json`, `--mode rpc`), and opt-in durable execution
(`ompig-slim durable run|status|resume`). This skill drives the real binary
through the repository's existing PTY/loopback smoke harnesses in `scripts/`
— never internal Go setters, test-only endpoints, or a binary from another
checkout. See `docs/usage.md` for the flag/key/slash-command reference.

## Launch

From the repository root:

```sh
make build   # -> bin/ompig-slim (also wires git hooks; idempotent)
```

There is no server to keep alive: launch means build once, then start each
drive in its own PTY/process with an isolated profile. Every canonical
harness creates its own `tempfile.TemporaryDirectory` (prefixes
`omp-model-menu-`, `ompig-quit-`, `ompig-subagent-ui-`, `omp-interrupt-*`,
`ompig-durable-*`) and points `HOME`, `PIG_HOME`, and `PI_HOME` at it, with
`PI_OFFLINE=1` / `PI_SKIP_VERSION_CHECK=1` / `PI_TELEMETRY=0` and, where the
scenario allows, `PIG_TEST_FAUX=1` (deterministic faux provider, no network,
no login). Two drives must never share one profile directory. Ready means
usable, not just alive: the model-menu harness waits for the observable
`interactive-ready` startup marker (via `PIG_STARTUP_TRACE=1`) before sending
any keys; other harnesses wait for their own visible markers. If the marker
does not appear within the harness timeout, the run is a failure — do not
drive a half-started instance.

## Doctor

Run this read-only check first, and again whenever anything looks off:

```sh
test -x ./bin/ompig-slim && ./bin/ompig-slim --version && ./bin/ompig-slim version && ./bin/ompig-slim --help >/dev/null && python3 --version
```

Expected: `--version` prints the pinned upstream Pi version (launcher probe,
e.g. `1.5.0`); `version` prints the ompig-slim/PiG/Pi/Go/platform identity.
If any step fails, run `make build` (and check `python3` exists). If the
binary was not built from this checkout (`make build` output path), rebuild
before driving. Never point a verification drive at the operator's real
`~/.pi` profile, and never double-drive a shared instance.

## Drive

Focused journey (model management — the canonical one-feature proof):

```sh
.agents/skills/verify-ompig-slim/helpers/model-management.sh
```

It runs `python3 scripts/smoke-test-model-menu.py ./bin/ompig-slim`, which
exercises the real user path in a PTY: startup → `/hotkeys` board → `/model`
→ Roles view → cycle-order edit → back to main screen → Alt+P session-only
`@role` picker → reopen Roles → confirmed custom-role deletion. It asserts
the persisted `settings.json` after each action while the app is running.

Other mapped journeys (one script per feature — see `features/`):

```sh
python3 scripts/smoke-test-quit.py ./bin/ompig-slim              # features/quit-summary.md
python3 scripts/smoke-test-subagent-ui.py ./bin/ompig-slim       # features/subagents.md
python3 scripts/smoke-test-interrupt-keys.py ./bin/ompig-slim    # features/interrupt-gesture.md
python3 scripts/smoke-test-durable.py ./bin/ompig-slim           # features/durable-execution.md
python3 scripts/smoke-test-streaming-rules.py ./bin/ompig-slim   # features/headless-modes.md
make smoke              # whole suite (builds first; durable-extension on Unix)
make smoke-built        # same suite against an already-built ./bin/ompig-slim
```

For a manual PTY drive, keep draining the master while waiting for exit
(never a bare `process.wait()` after the final key — see the learned rule in
`AGENTS.md`), and wait for the asserted content itself against the
accumulated capture, not a one-shot membership check.

## Evidence

Evidence lives in `.agents/skills/verify-ompig-slim/evidence/` and survives
cleanup. The helper writes `evidence/model-management.txt` (command, PASS
lines, observable actions asserted). For other journeys, capture the same
way, e.g.:

```sh
python3 scripts/smoke-test-quit.py ./bin/ompig-slim 2>&1 | tee .agents/skills/verify-ompig-slim/evidence/quit-summary.txt
```

Proof standard: exercise the real user path (PTY keys, CLI flags, durable
control files), and capture both the action and the resulting state — the
harness checks persisted settings, protocol framing/exit codes, events
files, and on-screen rows, not merely the final terminal frame. Verify side
effects (files written, rows inserted) alongside what is visible. Mocks
only at production boundaries the repo already isolates: the faux provider
(`PIG_TEST_FAUX=1`) and loopback SSE fixtures. Report a skipped/unreachable
entry point as skipped with its unmet precondition; do not claim it verified
via a different path.

## Cleanup

Each harness terminates only the exact child PID it started (no
kill-by-process-name) and removes its `TemporaryDirectory` profile/state in
a `finally`/context path. If a run is interrupted, find that run's child
(its temp prefix / parent PID), terminate that exact PID, and remove its
temp dir. Never `pkill ompig-slim`. Cleanup removes instances and scratch
state only — `evidence/` artifacts stay.

## Helpers

- `helpers/model-management.sh` — executable; runs the canonical PTY
  journey and tees output to `evidence/model-management.txt`. Invoke from
  the repository root as shown under Drive.

## Feature map

See `features/README.md` for the maintained index and driving conventions:

- `features/model-management.md` — `/model` Roles, cycle order, Alt+P picker.
- `features/subagents.md` — live child rows, thinking text, Agent Hub.
- `features/quit-summary.md` — post-teardown logo + session totals on `/quit`.
- `features/headless-modes.md` — `-p`, `--mode json`, `--mode rpc`.
- `features/durable-execution.md` — `durable run/status/resume`, events file.
- `features/interrupt-gesture.md` — double-Esc / Ctrl+C interrupt gestures and Alt+M steering.

Update the map when commands, keys, prompts, or observable side effects
change. Use `/maintain-verification-skill` to keep it honest as the app
changes.
