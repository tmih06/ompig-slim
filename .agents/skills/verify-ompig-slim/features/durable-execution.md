# Durable execution

## Sub-features

- `durable run` with a persistent state directory.
- `durable run --resident` and `durable resume --resident` multi-turn worker mode.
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

Run `python3 scripts/smoke-test-durable.py ./bin/ompig-slim` or `make smoke`.
The scenario drives the CLI boundary across one-shot SIGKILL recovery,
compaction recovery, and resident multi-turn execution (context recall,
duplicate sequence replay, mid-turn SIGKILL + resume, status fields, and the
exact `input` records of the events file).

## Gotchas

Use a fresh temporary state directory and a deterministic faux provider. Never
reuse a production durable state directory during verification.
