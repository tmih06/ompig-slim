# Durable execution

## Sub-features

- `durable run` with a persistent state directory.
- `durable run --resident` and `durable resume --resident` multi-turn worker mode.
- The separate [worker extension](../../../../docs/nightshift-worker.md) adds progress and `ask_lead`. A resident worker waits for an answer in the same conversation. A batch run reports `question` and exits zero.
- Sequenced control-file admission (`seq`, `id`, `content`/`text`) with steering and idempotent deduplication.
- `durable status` inspection (`turn`, `waiting`, `question`, `last_seq`, `events_offset`).
- `durable resume` after process interruption.
- An events file (`<state>/events.jsonl`, or `--events-file`) that alone
  rebuilds the conversation: `input`, text, tool, and `usage` records. A torn
  or lost file is rebuilt from the durable store.
- An optional control file.

## How to get to it (user POV)

Run `ompig-slim durable run [--resident] --state DIR --cwd REPO --model PROVIDER/MODEL
--request-id ID PROMPT`, inspect it with `durable status`, and resume it with
`durable resume [--resident] --state DIR`.

## Driving it with the repository smoke harness

Run `python3 scripts/smoke-test-durable.py ./bin/ompig-slim` for plain
SIGKILL recovery, resident turns, status, and transcript checks. Run
`make smoke-durable-extension` to include the separate binary. It verifies
progress through compaction and restart, the `ask_lead` round trip, and the
controller link. `make smoke` runs both sets on Unix.

## Gotchas

Use a fresh temporary state directory and a deterministic faux provider. Never
reuse a production durable state directory during verification.
