# Interrupt gestures

While a run is active, Escape and Ctrl+C are deliberate interrupt gestures: the first press shows guidance (or clears the draft, for Ctrl+C) and only a quick repeated press interrupts — a single press never aborts work or exits.

## Sub-features

- `interrupt-esc` shows the guide on first Escape and interrupts on a quick second Escape.
- `interrupt-ctrlc` clears a nonempty draft on first Ctrl+C (arming interruption), then a quick second Ctrl+C with an empty editor interrupts.
- `interrupt-idle` keeps idle behavior separate: Ctrl+C clears, a quick second idle Ctrl+C exits; idle double-Escape is unchanged.
- `interrupt-expiry` does not interrupt on a single or expired press, and ordinary editing input disarms the gesture.

## How to get to it (user POV)

- While an agent run is active: press Escape twice quickly, or Ctrl+C twice quickly (first press clears a nonempty editor draft).
- While idle: press Ctrl+C twice quickly to exit.

## Driving it with the repository PTY harness

Preconditions:

- `./bin/ompig-slim` built from this checkout (`make build`) and Doctor passes.
- Python 3 available; non-Windows PTY.
- The harness uses isolated temp profiles (`omp-interrupt-esc-`/`omp-interrupt-ctrlc-` TemporaryDirectories) and the deterministic faux provider (`PIG_TEST_FAUX=1`), driving raw Escape/Ctrl+C bytes through a PTY and reconstructing the terminal screen.

- **Escape guide, expired press.** Start a run, press Escape once, wait past the gesture window, and type ordinary editing input. Run `python3 scripts/smoke-test-interrupt-keys.py ./bin/ompig-slim`. Observable result: the guide shows in the working status, the run is not interrupted, and editing disarms the gesture.
- **Escape interrupt.** Start a run, press Escape twice quickly. Observable result: the active tool aborts and the TUI remains alive for the next prompt.
- **Ctrl+C clears draft first.** Start a run with a nonempty draft, press Ctrl+C once. Observable result: the draft clears and the run continues; a quick second Ctrl+C with the now-empty editor interrupts.
- **Single Ctrl+C never exits while working.** Press Ctrl+C once with an empty editor during a run and wait. Observable result: no exit, no interrupt.
- **Idle contrast.** At idle, Ctrl+C clears a draft and a quick second Ctrl+C exits. Observable result: exit only on the quick double press.
- **Proof.** Capture output to `../evidence/interrupt-gesture.txt` (`python3 scripts/smoke-test-interrupt-keys.py ./bin/ompig-slim 2>&1 | tee .agents/skills/verify-ompig-slim/evidence/interrupt-gesture.txt`). The harness keeps draining the master while waiting for exit (`wait_exiting`); a bare `process.wait()` after the final key can deadlock the harness itself. The command runs as part of `make smoke` on non-Windows platforms.

## Gotchas

- The working interruption state is run-scoped: a press in one run must not count toward interruption in the next run — test them as separate runs, not one continuous session.
- Ctrl+C during user bash execution keeps idle clear-or-exit behavior; it is not an agent turn, so do not expect the working guide.
- Keys owned by autocomplete, compaction, branch summaries, or user bash cancellation keep their existing meanings and are not interrupt gestures.
- Timing matters: "quick" is within the gesture window. A slow second press is an expired press and must not interrupt — assert the window behavior, not just the double press.
