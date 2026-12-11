# Durable execution

Durable execution runs a prompt unattended with crash recovery: state and an events transcript survive process death, `durable status` reports progress, and `durable resume` continues the same request instead of starting over.

## Sub-features

- `durable-run` executes a request into a persistent state directory.
- `durable-resident` keeps one worker conversation across turns (`run --resident`, `resume --resident`).
- `durable-status` reports `turn`, `waiting`, `question`, `last_seq`, and `events_offset`.
- `durable-resume` continues after SIGKILL without losing or duplicating events.
- `durable-events` writes `<state>/events.jsonl` (or `--events-file`) that alone rebuilds the conversation; a torn or lost file is rebuilt from the durable store.
- `durable-control` admits sequenced steering (`seq`, `id`, `content`/`text`) idempotently; the separate worker extension adds progress and `ask_lead`.

## How to get to it (user POV)

- Run `ompig-slim durable run [--resident] --state DIR --cwd REPO --model PROVIDER/MODEL --request-id ID PROMPT`.
- Inspect it with `ompig-slim durable status --state DIR`.
- Resume it with `ompig-slim durable resume [--resident] --state DIR`.
- Optionally append steering lines to a `--control-file` JSONL; read `<state>/events.jsonl` (or `--events-file`) for the transcript.

## Driving it with the repository smoke harness

Preconditions:

- `./bin/ompig-slim` built from this checkout (`make build`) and Doctor passes.
- A fresh temporary state directory per run and a deterministic faux provider; never reuse a production durable state directory.
- For the worker-extension scenarios, the nightshift worker binary built (`make build-nightshift-worker`).

- **Run and kill mid-turn.** Start a run, SIGKILL it mid-turn, then resume. Run `python3 scripts/smoke-test-durable.py ./bin/ompig-slim`. Observable result: PASS lines for SIGKILL recovery, and every event present exactly once in the rebuilt transcript.
- **Status.** While/after the run, inspect state. Run `ompig-slim durable status --state <temp-state>` (the harness does this internally); observable result: `turn`/`waiting`/`last_seq`/`events_offset` fields consistent with the events file.
- **Events file rebuild.** Delete or tear the last line of `events.jsonl`, resume, and confirm the file is rebuilt from the durable store. Observable result: harness PASS for the lost/torn-events scenarios; the rebuilt file holds `input`, text, tool, and `usage` records.
- **Resident turns.** Run `durable run --resident`, send a second turn, then `durable resume --resident`. Observable result: both turns in one conversation in the events file; a batch (non-resident) `ask_lead` instead reports `question` and exits zero.
- **Worker extension.** Include the separate worker binary. Run `make smoke-durable-extension`. Observable result: PASS for progress through compaction and restart, the `ask_lead` round trip, and the controller link.
- **Proof.** Capture the harness output to `../evidence/durable-execution.txt` (`python3 scripts/smoke-test-durable.py ./bin/ompig-slim 2>&1 | tee .agents/skills/verify-ompig-slim/evidence/durable-execution.txt`) and keep the temp state's `events.jsonl` excerpt showing the resumed turn. Exit code alone is not proof.

## Gotchas

- The events file is derived from the durable store, never from a conversation view's window or delivered notifications alone — assert against the store/status, not the terminal view.
- A torn final line must be cut back to the last whole line; a glued-on retry line is a failure, not a cosmetic issue.
- A held question's reply applies only to the state that request was built from; offsets from one events file must not move another's.
- Use a fresh temp state dir and faux provider; pointing `durable` at a real workdesk state directory during verification can corrupt live work.
- `make smoke` runs both durable sets on Unix; on Windows use `scripts/smoke-test-windows.py` coverage instead.
