# Interrupt and steering gestures

While a run is active, Escape and Ctrl+C are deliberate interrupt gestures: the first press shows guidance (or clears the draft, for Ctrl+C) and only a quick repeated press interrupts — a single press never aborts work or exits. Alt+M is the explicit steering gesture: it submits the current editor draft to the steering lane, which is delivered after the current tool batch and before the next model request without aborting active work; while idle it acts as ordinary submit.

## Sub-features

- `interrupt-esc` shows the guide on first Escape and interrupts on a quick second Escape.
- `interrupt-ctrlc` clears a nonempty draft on first Ctrl+C (arming interruption), then a quick second Ctrl+C with an empty editor interrupts.
- `interrupt-idle` keeps idle behavior separate: Ctrl+C clears, a quick second idle Ctrl+C exits; idle double-Escape is unchanged.
- `interrupt-expiry` does not interrupt on a single or expired press, and ordinary editing input disarms the gesture.
- `steer-active` sends an Alt+M draft to the active run's steering lane and delivers it before the next model request.
- `steer-idle` submits an Alt+M draft as ordinary input while idle.
- `steer-hint` shows the active steering key in collapsed startup help and next to the working spinner.

## How to get to it (user POV)

- While an agent run is active: type a draft and press Alt+M to steer; press Escape twice quickly, or Ctrl+C twice quickly (first press clears a nonempty editor draft), to interrupt.
- While idle: type a draft and press Alt+M to submit it; press Ctrl+C twice quickly to exit.

## Driving it with the repository PTY harness

Preconditions:

- `./bin/ompig-slim` built from this checkout (`make build`) and Doctor passes.
- Python 3 available; non-Windows PTY.
- The harness uses isolated temp profiles (`omp-steer-key-`/`omp-interrupt-esc-`/`omp-interrupt-ctrlc-` TemporaryDirectories) and a deterministic loopback SSE model, driving raw Escape/Ctrl+C/Alt+M bytes through a PTY and reconstructing the terminal screen.

- **Alt+M active steering.** Start a run with `Run: wait for release`, confirm the working status shows `alt+m to steer`, type `STEER_WHILE_WORKING`, and press Alt+M. Run `python3 scripts/smoke-test-interrupt-keys.py ./bin/ompig-slim`. Observable result: the draft clears, `Steering: STEER_WHILE_WORKING` appears, and the controlled tool remains active until the harness writes `.pig-faux-tool-release`; the deterministic `Steered` response then proves the text reached the next model request.
- **Escape guide, expired press.** Start a run, press Escape once, wait past the gesture window, and type ordinary editing input. Run the same command. Observable result: the guide shows in the working status, the run is not interrupted, and editing disarms the gesture.
- **Escape interrupt.** Start a run, press Escape twice quickly. Observable result: the active tool aborts and the TUI remains alive for the next prompt.
- **Ctrl+C clears draft first.** Start a run with a nonempty draft, press Ctrl+C once. Observable result: the draft clears and the run continues; a quick second Ctrl+C with the now-empty editor interrupts.
- **Single Ctrl+C never exits while working.** Press Ctrl+C once with an empty editor during a run and wait. Observable result: no exit, no interrupt.
- **Idle contrast.** At idle, Ctrl+C clears a draft and a quick second Ctrl+C exits. Observable result: exit only on the quick double press.
- **Proof.** Capture output to `../evidence/interrupt-gesture.txt` (`python3 scripts/smoke-test-interrupt-keys.py ./bin/ompig-slim 2>&1 | tee .agents/skills/verify-ompig-slim/evidence/interrupt-gesture.txt`). The harness keeps draining the master while waiting for exit (`wait_exiting`); a bare `process.wait()` after the final key can deadlock the harness itself. The command runs as part of `make smoke` on non-Windows platforms.

## Gotchas

- Do not prove steering by only checking that the editor cleared: clearing is local editor behavior. The proof must include either the pending steering row or the next provider request.
- Steering does not abort the in-flight model stream or tool; it is delivered at the next model-request boundary. Terminal key mapping can intercept Alt before the application receives it.
- The working interruption state is run-scoped: a press in one run must not count toward interruption in the next run — test them as separate runs, not one continuous session.
- Ctrl+C during user bash execution keeps idle clear-or-exit behavior; it is not an agent turn, so do not expect the working guide.
- Keys owned by autocomplete, compaction, branch summaries, or user bash cancellation keep their existing meanings and are not interrupt gestures. Enter keeps its existing behavior: accept autocomplete when open, otherwise submit or steer.
- Timing matters: "quick" is within the gesture window. A slow second press is an expired press and must not interrupt — assert the window behavior, not just the double press.
