# Use the durable worker extension

The Linux `ompig-nightshift-worker` executable hosts the same PiG Durable runtime
as `ompig-slim`. It carries the `nightshift-worker@1` extension in a separate
binary. A plain `ompig-slim` install does not include the extension or the
controller link. Neither executable loads durable extensions from the workspace.

## Install and start a worker

Nightshift installs the worker archive for the exact ompig-slim release used
in its image. It verifies the published SHA-256 and checks the binary version
and extension ID. From source, run `make build-nightshift-worker` and install
`bin/ompig-nightshift-worker` outside the worker's clone.

Start a workdesk with an explicit extension selection:

```sh
ompig-nightshift-worker durable run --extension nightshift-worker@1 \
  --state /data/workdesk --cwd /work/repo --model provider/model \
  --request-id ticket-123 -- 'Implement the ticket and report progress'
```

Add `--resident` to keep the worker alive across turns. The host saves the pin
in `job.json` before admitting the first input. Use the same executable to
inspect and resume. Do not repeat the pin on resume:

```sh
ompig-nightshift-worker durable status --state /data/workdesk
ompig-nightshift-worker durable resume --state /data/workdesk
```

Status reads committed state. It starts neither inference nor the controller
link. The extension does not contact a controller on its own. Local users can
report progress without a controller and submit follow-up messages through the
[control file](durable.md#resident-multi-turn-mode).

To connect a resident worker to a controller, run the link beside it:

```sh
ompig-nightshift-worker link --state /data/workdesk \
  --url https://controller.example/v1/link/worker-1 --token-file /data/token
```

## Upgrade an existing workdesk

1. Stop the old worker and the old `ompig-slim durable link`. Let the link
   finish its final upload. Do not send a controller stop to pause for an
   upgrade. A controller stop writes a stop record into `control.jsonl`.
2. Back up the entire workdesk directory and workspace while no writer owns
   them. Keep the existing event and control file paths and the same absolute
   workspace path. Keep the old image and its launch configuration.
3. Install the pinned worker binary. To inspect an unpinned workdesk before
   changing it, use `ompig-nightshift-worker durable status --extension
   nightshift-worker@1 --state /data/workdesk`.
4. Run `ompig-nightshift-worker durable enable --extension nightshift-worker@1
   --state /data/workdesk`. The command takes the workdesk owner lock and saves
   the pin. Repeating the command with the same pin does not change the state.
5. Resume the worker and start the new link. Verify the question or progress
   checkpoint and check that the controller uses the existing transcript and
   inbox cursors. Nightshift runs the enable step before resuming its workers.

The upgrade retains the original SQLite journal, transcript, and inbox file.
A plain binary or a worker with a different extension pin refuses to resume a
pinned workdesk. It does not run with a different tool set.

To roll back **before enabling**, restart the old image and its old link. To
roll back **after enabling**, stop the new worker and link. Restore the full
pre-upgrade snapshot with the old image and launch configuration. If the
controller saw post-upgrade events or delivered new messages, reconcile its
worker state with the snapshot before reconnecting. If you cannot reconcile
it, start a new worker identity and keep the old workdesk for inspection.
Do not edit `job.json` to remove the pin or point an old image at upgraded
state.

## Ask the lead

`ask_lead` ends a turn with one blocking question. Call it alone in the tool
round. A resident worker reports `waiting: true` and the question when it has
no other input. The next admitted control message answers it in the same
conversation. A batch run reports `status: question` and exits zero. A receipt
uses the committed tool result for its own submission, so it cannot show a
question from a later turn.

Use `ask_lead` for a decision or input the lead must supply. For routine
progress, use `update_progress`.

## The link

`ompig-nightshift-worker link` runs beside a resident worker and connects it to a controller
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
- `status` is the worker's `durable status` receipt without `events` and `usage`, plus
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

## Progress checkpoint

The worker extension exposes a bounded `ompig.progress` conversation document. The
model can replace it through the `update_progress` tool with criteria, completed
work, current step, constraints, decisions, blockers, and the next action. Each
committed revision is tied to the immutable assignment request ID. Completed work
is an agent claim and does not mean that tests passed or that factory acceptance
is complete.

The status receipt includes `progress.present` and the latest committed
checkpoint. A missing document is reported as `present: false`, including for
state created by an older binary. Status reads the canonical SQLite store.
A crash before the checkpoint transaction commits leaves the previous revision
visible. Resumed model context includes only committed progress, never transient
streamed prose. The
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
