# Quit summary

On `/quit`, after the terminal UI closes, the terminal shows the startup logo and a session summary — message and tool-call counts, token usage (including cached input and cache writes), recorded cost when positive, and a resume command for saved sessions.

## Sub-features

- `quit-summary` prints logo and totals after alternate-screen teardown.
- `quit-saved` includes a resume command for a saved session.
- `quit-memory` shows usage without a resume command for an in-memory session.
- `quit-redirected` prints no summary when stdout is redirected.

## How to get to it (user POV)

- Type `/quit` in the interactive editor (regular or fullscreen mode).

## Driving it with the repository PTY harness

Preconditions:

- `./bin/ompig-slim` built from this checkout (`make build`) and Doctor passes.
- Python 3 available.
- The harness uses an isolated temp profile (`HOME`/`PIG_HOME`/`PI_HOME` = a `TemporaryDirectory`) and a loopback model returning known token/cost totals.

- **Saved session.** Run one turn, then type `/quit`. Run `python3 scripts/smoke-test-quit.py ./bin/ompig-slim`. Observable result: after teardown the logo and summary show the known message/tool counts and token totals (input incl. cached, cache writes, output), cost when positive, and a resume command.
- **In-memory session.** Repeat without a persisted session file. Observable result: the same totals with no resume command.
- **Empty session and custom session dir.** Quit an untouched session, and one under a custom session directory. Observable result: zero/empty totals render correctly and the resume command quotes the custom path.
- **Fullscreen.** Repeat in fullscreen mode. Observable result: the summary follows alternate-screen teardown (not painted into the alternate screen and lost).
- **Proof.** Capture output to `../evidence/quit-summary.txt` (`python3 scripts/smoke-test-quit.py ./bin/ompig-slim 2>&1 | tee .agents/skills/verify-ompig-slim/evidence/quit-summary.txt`). The harness asserts known totals, not just that "something printed"; the artifact must show those PASS lines. The command also runs as part of `make smoke`.

## Gotchas

- Totals are the session accounting (same as `/session`, including usage from a resumed session) — do not expect Copilot-credit estimates or repository change totals.
- Redirected stdout receives no summary by design; asserting one there is a wrong expectation.
- Cost appears only when positive; a zero-cost fixture legitimately omits it.
- Keep draining the PTY master while waiting for exit after `/quit`; a bare wait can deadlock behind a full PTY buffer.
