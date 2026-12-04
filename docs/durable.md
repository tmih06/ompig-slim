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
ompig-slim durable link --state /data/workdesk \
  --url https://controller.example/v1/link/worker-1 --token-file /data/token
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
multiple tool rounds without another human prompt. The sandbox supplies any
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
`done` and `unanswered`, with `reason` for a failure; a non-resident run whose
last turn ended in `ask_lead` ends `question` instead of `done`. Receipts and
`status` include:

- `turn`: count of committed `input` submissions (1 for the initial prompt, 2+
  for follow-up turns).
- `waiting`: `true` when the assignment is resident, at least one submission is
  `done`, no submission is `queued` or `placed`, and the latest submission is
  `done`.
- `question`: the pending `ask_lead` question, or `""` when none is waiting.
- `last_seq`: highest positive `seq` admitted under `<request-id>/<seq>` (0 if
  none).
- `events_offset`: current byte size of the events file (`--events-file` flag,
  persisted `job.json` path, or `<state>/events.jsonl` if present; 0 otherwise).

An execution command exits nonzero on an error or `unanswered`; a run ending
`question` exits zero. `status` returns zero when inspection succeeds,
including when inspecting failed work.
Diagnostics go to stderr in the executable. SIGINT/SIGTERM stop the current host
and leave pending work recoverable rather than aborting the assignment.

**`done` means the agent produced an answer, not that the ticket is proven
correct, tests passed, a PR exists, or review is approved.** The answer may report
a blocker. Verification and factory acceptance policy are caller-owned. This is
not a ticket queue, GitHub workflow controller, approval service, or a daemon
that restarts itself.

## Asking the lead

The model can call `ask_lead` with one blocking question. The tool commits the
question in the Durable store and ends the turn. A resident worker then reports
`waiting: true` with `question` set. The next control-file user message is the
answer to that question, not a new instruction: admitting it places an input
entry after the question in the transcript, which clears the pending question
when the answer turn starts. Queued input follows the same transcript order.

A batch run without `--resident` cannot wait for an answer. When it ends with a
question it reports `status: "question"` and exits zero, because asking the
lead is the designed end of that run. `durable status` reports the same state.

Use `ask_lead` only for a decision or input the lead must supply. It is not for
routine confirmations, progress reports, or questions the repository and tools
can answer. Questions are limited to 2,000 characters. The question checkpoint
survives restart and resume because it is committed in the same canonical
SQLite store as the rest of the conversation.

## The link

`durable link` runs beside a resident worker and connects it to a controller
over one outbound HTTP long poll, so the controller never has to enter the
worker's machine. Its only network peer is `--url`; it loads no profile and no
credentials, honors `HTTPS_PROXY`, and follows no redirect. `--events-file` and
`--control-file` default to `events.jsonl` and `control.jsonl` in the state
directory; without the flag the link resolves the events file the way `run`,
`resume`, and `status` do, through the path `job.json` recorded.

Each request is a `POST` with `Authorization: Bearer <token file contents>`:

```json
{"after": 2, "from": 400, "events": [{"offset": 512, "id": "3:0:0", "type": "text"}], "status": {}}
{"ackedOffset": 512, "messages": [{"seq": 3, "id": "m-3", "text": "..."}], "stop": false}
```

- `after` is the highest inbox `seq` written to the control file. The answer
  carries only higher ones, which the link appends and syncs before `after`
  moves. A restarted link reads `after` back from the control file.
- `from` is the byte where the first of `events` starts.
- `events` are the next whole lines of the events file above `ackedOffset`, at
  most 256 or 768 KiB. `offset` is where the line ends in the file. A line over
  256 KiB is sent without `input`, with `content` and `output` cut short, and
  with `"truncated": true`; the file keeps it whole.
- `status` is the `durable status` receipt without `events` and `usage`, plus
  the clone's `branch` and `diffStat`.
- The controller may hold a request that has nothing new. When the worker has
  news meanwhile, the link abandons it and sends another. While idle it only
  stats the events file and the workdesk twice a second.
- A `401` ends the link with an error. Any other failure is retried after 1 s,
  doubling up to 30 s.
- `"stop": true` appends `{"stop":true}` to the control file. A resident worker
  reads it, lets the running tool call finish, and exits with status 0; the turn
  stays recoverable in SQLite. The link waits for the worker to release the
  workdesk, uploads the rest, and exits. A controller repeats `stop` in every
  answer until then, since the link may abandon an answer or fail to write it.
- On `SIGINT` or `SIGTERM` the link uploads what is left, for at most 3 s.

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
- Host assignment format version 1 is checked before resume. PiG also checks and
  migrates its storage schema. Pin images and back up before upgrades: an older
  image may not understand a store written by a newer one.

A SIGKILL does not roll back file edits, Git actions, API calls, or external
jobs. It also does not necessarily terminate shell descendants if only the
harness process dies. Contain the entire process tree in the sandbox; before
recovering from a host-only crash, terminate or reconcile surviving commands.
An unsafe-tool error informs the agent but cannot prevent it from choosing to
issue an equivalent command again. Use external idempotency keys and reconciliation
for push/PR/CI/deploy effects. This mode does not claim distributed fencing.

`status` does not execute tasks, but opening the SQLite adapter performs schema
checks/migrations. Do not use a different binary version as a live viewer during
an upgrade. Model/provider configuration must be restored for execution/resume;
status needs only the state directory.

## Progress checkpoint

Durable coding runs expose a bounded `ompig.progress` conversation document. The
model can replace it through the `update_progress` tool with criteria, completed
work, current step, constraints, decisions, blockers, and the next action. Each
committed revision is tied to the immutable assignment request ID. Completed work
is an agent claim and does not mean that tests passed or that factory acceptance
is complete.

The status receipt includes `progress.present` and the latest committed
checkpoint. A missing document is reported as `present: false`, including for
state created by an older binary. Status only opens the canonical SQLite store.
The checkpoint is committed in the same Durable transaction as the tool result,
so a crash before that commit leaves the previous revision visible. Resumed model
context includes only committed progress, never transient streamed prose. The
checkpoint uses latest-document semantics and caps each list at 16 items, each
text value at 500 characters, and revisions at 1,000,000.

## Progress precedence

The immutable assignment remains binding. The latest committed checkpoint
governs reported progress over conflicting summaries and older updates.
After compaction, PiG rebuilds the prompt sections from current committed state
and omits retained older `pi.system` entries. The next prepared request carries
the current `ompig_progress` section beside the summary. The section states
these rules to the model:

- **The assignment is immutable.** Its request ID binds the checkpoint, and a
  host refuses a checkpoint written by another assignment.
- **The newest committed revision governs reported state.** It replaces the
  revision before it.
- **A generated summary describes history.** It cannot drop a criterion,
  constraint, blocker, or next action the checkpoint commits, and cannot reopen
  work the checkpoint supersedes. The summarizer reads the transcript without
  system messages, so it may never have seen the checkpoint.
- **Only `update_progress` changes the checkpoint.** Prose in an answer, a
  summary, or an older message changes nothing.

A completed-work entry stays an agent claim, and `done` still means the agent
answered. Between compactions, recent context can contain older section updates
and tool arguments. They remain history, not competing checkpoints. Compaction
folds that history and rebuilds one current baseline instead of pinning all
revisions. PiG's recent-context and token-reserve behavior is unchanged.

These are instructions to the model, not a semantic validator for summaries or
progress updates. The 16-item and 500-character caps bound the checkpoint. An
unmet criterion omitted from a later explicit progress update is no longer in
that document. The immutable assignment does not change.

Summary generation and publication still use PiG's compaction task. Its pinned
range and retry state survive a crash. Summary placement and task completion
share one Durable transaction, so a response lost before that commit can be
regenerated without creating another authoritative checkpoint.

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

The additional vendored packages are unmodified production Go source from PiG
v0.7.0, commit `beb56447c476da70d05d8e1e1ca9e993b367cb8b`, selected from the
transitive closure of `durable/harness`, `durable/tools`,
`durable/storage/sqlite/node`, and `durable/env/node`. Existing vendored packages
and personal patches were not replaced. No module version was changed. The
separate core driver, extra storage backends, upstream oracle fixtures, and
Durable Code Mode were not added: they are not used by this host.

```sh
make check
make race
make build
python3 scripts/smoke-test-durable.py ./bin/ompig-slim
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
