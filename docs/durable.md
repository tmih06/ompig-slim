# Durable headless workdesks

`ompig-slim durable` is an opt-in headless host for PiG Durable. Running
`ompig-slim` normally still uses the daily coding agent, with the same TUI,
settings, extensions, tools, RPC interface, and session files as before.

## Commands

```sh
ompig-slim durable run \
  --state /data/workdesk \
  --cwd /work/repo \
  --model anthropic/claude-sonnet-4-5 \
  --request-id ticket-123 \
  'Implement the ticket, run its checks, and review the diff'

ompig-slim durable resume --state /data/workdesk
ompig-slim durable status --state /data/workdesk
ompig-slim durable run --state /data/workdesk --cwd /work/repo \
  --model provider/model --request-id ticket-123 --events-file /data/events.jsonl \
  'Implement the ticket'
ompig-slim durable run --resident --state /data/workdesk --cwd /work/repo \
  --model provider/model --request-id ticket-123 --events-file /data/events.jsonl \
  'Implement the ticket'
ompig-slim durable resume --resident --state /data/workdesk
ompig-slim durable --help
```

Choose an exact configured `provider/model` identity. If the model is not in the
cached catalog (for example, an account-discovered model on a fresh profile),
durable execution refreshes that provider's catalog with a bounded timeout
before giving up. Credentials and provider
configuration use the existing profile, including configured broker-backed
credentials. No credentials are copied into the workdesk. Project settings,
model roles, skills, MCP servers, ordinary coding-agent extensions, Code Mode,
and interactive confirmations are **not automatically loaded** in this mode.
The initial instruction tells the agent to inspect repository instructions,
implement the objective, verify it, inspect its diff, and report blockers.
Its native Durable tools are `read`, `write`, `edit`, and `bash`; they can perform
multiple tool rounds without another human prompt. For progress reporting or
Nightshift workers, install the separate [worker extension](nightshift-worker.md).
The plain executable does not load its tools or connect to a controller. The sandbox supplies any
language runtimes, Git identity, dependencies, and network permissions needed.

A state directory belongs to **one immutable assignment**: request ID, prompt,
absolute working directory, model, turn budget, and resident mode. Repeating the
same `run` returns the existing submission; a changed assignment is refused. Use
a new state directory for another ticket or an intentional new attempt. `resume`
uses the original assignment and requires no repeated prompt or model flags.
`--max-turns N` on the first `run` bounds tool rounds (default 100). Resume does
not reset this budget or automatically retry a terminal failure. PiG's default
model retry policy and restart limit bound repeated crashes; a terminal
`unanswered` result needs an operator/factory decision, not endless restarts.

Commands write one JSON submission receipt to stdout per completed turn. The
optional `--events-file` writes committed input, text, tool-call, and
tool-result records as JSONL while the conversation advances, deduplicating
existing event IDs when resumed; passing `--events-file` on `run` persists its
absolute path in `job.json` so `status` and `resume` reuse it automatically.
Without the flag every assignment writes `events.jsonl` in the state directory,
so the file alone can rebuild the conversation:

- Each admitted message is an `input` record whose `request_id` is the
  submission's deduplication key (`<request-id>`, `<request-id>/<seq>`, or
  `<request-id>/offset-<n>`). Compaction summaries and reset handoffs are not
  inputs and are not recorded.
- A `usage` record follows each model response. Its `stop_reason` is `stop` or
  `length` when the response ends the turn.
- `at` is the committed message's time in Unix milliseconds.

The file is a copy of the durable store in entry order. A host starting on a
workdesk drops a half-written last line and appends whatever the file lacks, so
a crash, or a lost file, loses nothing. The optional
`--control-file` reads JSONL objects such as
`{"seq":1,"id":"msg-1","content":"Please also inspect the failing test"}` (or
`{"text":"..."}`) and admits them as follow-up Durable inputs with busy steering
(`WhenBusySteer`). These are adapter streams, not a second Durable journal; the
SQLite/WAL state remains authoritative.

### Resident multi-turn mode

Pass `--resident` to `durable run` (or `durable resume` on a resident workdesk)
to keep the worker process alive across turns instead of exiting after the first
answer. `resume --resident` is refused for a workdesk created without
`--resident`.

- If `--control-file` is omitted in resident mode, it defaults to
  `<state>/control.jsonl`.
- Messages with a positive integer `seq` are admitted under the deterministic
  request ID `<request-id>/<seq>`. Already-admitted sequences are seeded from
  SQLite on startup and dropped on live or post-restart replay. Messages without
  a positive `seq` use `<request-id>/offset-<n>`, where `<n>` is the line's byte
  offset in the control file, in both one-shot and resident mode. Replays and
  retries of the same line therefore reuse its submission. Offsets repeat after
  truncation, so a producer that rotates or truncates the control file must use
  `seq`; otherwise a new line at a used offset is dropped.
- A control file that cannot be read, or a message that cannot be submitted,
  produces a JSON diagnostic on stderr, once per distinct error, and is retried
  on the next poll. A missing control file is not an error.
- A line `{"stop":true}` ends a resident worker once no tool call is running;
  later lines are not admitted. It stays in the control file, so resuming a
  stopped worker stops it again: delete that line first to carry on.
- Control messages are submitted with `WhenBusySteer`: while a turn is active,
  they steer that turn through PiG Durable's inbox; while the worker is waiting
  between turns, they start the next turn in the same conversation.
- While idle, the control watcher polls file size every 250 ms via `os.Stat` and
  only opens and reads from its current byte offset when new data arrives
  (resetting to offset 0 on truncation).
- After each completed turn, resident mode emits one JSON receipt line to stdout
  and returns to the waiting state. `SIGINT`/`SIGTERM` while waiting exits with
  status `0`; cancellation mid-turn leaves the unsettled work recoverable in
  SQLite for `durable resume --resident`.
- A receipt is printed only once the events file holds its turn and is flushed.
  If that fails, the host prints no receipt and exits with the error; a partial
  line is cut, and a resume writes what is missing and reports the turn.

```json
{"request_id":"ticket-123","status":"done","answer":"Implemented ...","turn":1,"waiting":true,"question":"","last_seq":0,"events_offset":512}
```

`status` reads committed records across all submissions in SQLite without
starting a scheduler or resolving model credentials. It may briefly wait for a
SQLite transaction; it is not a live stream. Before admission it reports
`pending`; an admitted input may be `placed` or `queued`. Terminal statuses are
`done` and `unanswered`, with `reason` for a failure. Receipts and `status` include:

- `turn`: count of committed `input` submissions (1 for the initial prompt, 2+
  for follow-up turns).
- `waiting`: `true` when the assignment is resident, at least one submission is
  `done`, no submission is `queued` or `placed`, and the latest submission is
  `done`.
- `question`: `""` on a plain workdesk. An extension can project a committed question.
- `last_seq`: highest positive `seq` admitted under `<request-id>/<seq>` (0 if
  none).
- `events_offset`: current byte size of the events file (`--events-file` flag,
  persisted `job.json` path, or `<state>/events.jsonl` if present; 0 otherwise).

An execution command exits nonzero on an error or `unanswered`. `status` returns
zero when inspection succeeds, including when inspecting failed work.
Diagnostics go to stderr in the executable. SIGINT/SIGTERM stop the current host
and leave pending work recoverable rather than aborting the assignment.

**`done` means the agent produced an answer, not that the ticket is proven
correct, tests passed, a PR exists, or review is approved.** The answer may report
a blocker. Verification and factory acceptance policy are caller-owned. This is
not a ticket queue, GitHub workflow controller, approval service, or a daemon
that restarts itself.

## Recovery contract

- `job.json` is an atomic, fsynced admission intent. It is written before an input
  can execute. A crash before SQLite admission is bridged by replaying this intent
  with the same Durable `requestId`; a response lost after admission likewise
  does not admit the objective twice.
- `session.sqlite` and its WAL are PiG's canonical Durable store. Conversation
  entries, tool intents/results, task checkpoints, and retry state belong to
  PiG, not a second application execution journal. A host reopens this storage,
  reinstalls the same registry/environment, and submitting the original request
  resumes scheduling. The implementation uses `durable/harness.OpenHarness`.
- Interrupted model calls count as failed attempts and may be resent under the
  retry policy. A committed partial is an aborted attempt, not an exact-token
  continuation. Model usage and charges can repeat after interruption.
- Generation and compaction retries share the provider failure categories and
  honor known retry deadlines. The scheduled retry time belongs to PiG's
  existing persisted checkpoint. Authentication, billing, invalid requests,
  and quota failures without a known reset remain terminal unless an existing
  account fallback resolves them. Resumption does not reset the retry budget.
- Tools follow PiG's replay policies. Unsafe interrupted calls are **not**
  automatically rerun: the next model request receives an interruption result
  saying they may have partially executed. Completed calls remain completed.
  This is not an exactly-once guarantee for commands or external services.
- `owner.lock` is a nonblocking OS advisory lock held for the writer's entire
  lifetime, including shutdown. Another writer fails immediately. The file may
  remain after a crash; the kernel lock, not file existence, determines ownership.
  Never delete/recreate the lock file to bypass an owner.
- State directories are private (`0700` on Unix, a protected current-user DACL
  on Windows). Assignment and database files use `0600` on Unix and inherit the
  private directory ACL on Windows. Assignment files are flushed before rename;
  only Unix also flushes the directory. SQLite WAL uses `synchronous=FULL` for
  task persistence. Durability depends on the filesystem and storage honoring flushes.
  Deferred streaming progress is not an acknowledged task checkpoint.
- The host checks the assignment format and required extension pin before resume.
  PiG also checks and migrates its storage schema. Pin images and back up before
  upgrades. An older image may not understand a store written by a newer one.

A SIGKILL does not roll back file edits, Git actions, API calls, or external
jobs. It also does not necessarily terminate shell descendants if only the
harness process dies. Contain the entire process tree in the sandbox; before
recovering from a host-only crash, terminate or reconcile surviving commands.
An unsafe-tool error informs the agent but cannot prevent it from choosing to
issue an equivalent command again. Use external idempotency keys and reconciliation
for push/PR/CI/deploy effects. This mode does not claim distributed fencing.

`status` opens SQLite read-only. It checks the schema and does not migrate it.
Use the writer's binary version to inspect the workdesk during an upgrade.
Restore model and provider configuration to execute or resume. Plain status
only needs the state directory.

## Agent Sandbox deployment

Persist **both** the state directory (entire directory, WAL included) and the
repository (`.git`, untracked files, and uncommitted edits). Use the same absolute
workspace path after restart. Put retained artifacts on persistent storage too;
PiG shell-output spill files in a temporary filesystem are not recoverable
artifacts. Database transactions are not atomic snapshots of arbitrary files or
external systems.

Use one sandbox/process owner per workdesk. Agent Sandbox manages the pod;
configure its container command to `durable resume --state ...` after initial
admission. The orchestrator must restart the process when pending work remains,
and distinguish terminal errors from recoverable infrastructure interruption.
The volume must support SQLite locking/WAL and OS advisory file locks correctly;
not every network filesystem does. Test your chosen CSI/storage class. A PVC is
not a backup: configure retention and SQLite-aware backup/restore separately.
This change does not ship a Kubernetes controller or cluster manifest.

## Maintenance and verification

The host uses the vendored PiG v0.7.0 Durable harness, tools, SQLite storage,
and native execution environment. The SQLite adapter has a local read-only
open path for inspection. Execution and recovery still use PiG's normal
writable journal.

```sh
make check
make race
make build
python3 scripts/smoke-test-durable.py ./bin/ompig-slim
make smoke-durable-extension
go test -mod=vendor ./internal/workdesk -coverprofile=/tmp/workdesk.cover
```

The Go tests use isolated profiles, temporary workspaces, a local OpenAI SSE
fixture, and actual child processes. They cover autonomous edits/checks,
compaction precedence and recovery across a crash, close/reopen and SIGKILL
recovery, unsafe shell interruption, repeated crash limits, writer exclusion,
submission deduplication, cancellation, immutable assignment conflicts, turn
budgets, admission intent before database creation, and private storage. The
compaction tests force automatic compaction with a small-context model and a
stale generated summary, then read the real outgoing request. The compiled-binary
smoke test covers CLI dispatch, SIGKILL/resume, status, admission deduplication,
preserved workspace data, a compaction followed by SIGKILL and resume, and the
ordinary version command. The smoke test is part of `make smoke`.
Kubernetes pod replacement, CSI failure, node/power loss, and remote-service
idempotency must be verified in the deployment environment; local process tests
do not certify those guarantees.
