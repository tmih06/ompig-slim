# Interrupt gestures

## Behavior

While an agent run is active, Escape and Ctrl+C are deliberate interrupt
gestures rather than immediate abort keys. The first Escape shows a guide in the
working status. A quick second Escape interrupts the run. Ctrl+C first clears a
non-empty editor draft; that clear also arms interruption, so a quick second
Ctrl+C with an empty editor interrupts. A single Ctrl+C never exits while the
agent is working. Ordinary editing input disarms the gesture.

Idle behavior remains separate. Ctrl+C still clears the editor and a quick
second idle Ctrl+C exits. Idle double-Escape behavior is unchanged. Keys already
owned by autocomplete, compaction, branch summaries, or user bash cancellation
keep their existing meanings.

## Verification

```sh
make build
python3 scripts/smoke-test-interrupt-keys.py ./bin/ompig-slim
```

The smoke test uses isolated temporary profiles and the deterministic Faux
provider. It drives raw Escape and Ctrl+C bytes through a PTY, reconstructs the
terminal screen, checks the guide and draft clearing, confirms that single or
expired presses do not interrupt, and confirms that quick repeated presses abort
the active tool while the TUI remains alive. The command runs as part of
`make smoke` on non-Windows platforms.

## Gotchas

The working interruption state is run-scoped. A press in one run must not count
toward interruption in the next run. Ctrl+C behavior belongs to an active agent
turn; user bash execution can make the input state non-idle without being an
agent turn, so it must keep the idle clear-or-exit behavior.
