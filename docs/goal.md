# Goal contract

`/goal <objective>` starts one autonomous objective for the session. PiG owns the
agent loop and the model-facing built-in `goal` tool. The shared tracker lives in
PiG's `coding/goal` package; `internal/goalext` owns the slash command, widget,
and settlement boundary without registering a tool of its own. `/new` starts a
new session and discards the old session's completed goal so it cannot block a
new objective; incomplete goals survive that session replacement, and reload or
resume keeps the goal too.

At each successful settlement boundary, the extension pokes an active goal to
request another turn until the goal leaves `active`. The blocker policy bounds
this behavior, because a model that keeps reaching the same dead end would
otherwise be poked forever.

## States and transitions

| From | Operation | To |
|---|---|---|
| none | `create` | active |
| active | `pause`, model error after retries, or three identical blocker reports | paused |
| active | `complete` | complete |
| paused | `resume` | active, and the objective restarts |
| active, paused | `complete` | complete |
| any | `drop` | none |

The operations are split by surface. The model's `goal` tool reports state and
outcomes — `get`, `complete`, `pause`, `blocked`, and `progress` — and neither
lists nor accepts `create`, `resume`, or `drop`: starting an objective, reviving
stopped work, and discarding the goal are human decisions, so those controls
live only in the `/goal` command. An operation the tool does not know is an
error, so a guessed lifecycle call changes nothing.

A settled goal accepts no blocker or progress report, so a late report or a
pending automatic continuation cannot restart work a human stopped. An aborted
run (`Esc`) pauses the goal rather than completing it. A model error also pauses
the goal once the runtime finishes its retry and recovery attempts. This includes
quota errors. No automatic poke follows the error. `/goal resume` explicitly
restarts the objective after the error is resolved.

Only `resume` reanimates a paused goal. Continuation happens at a settlement
boundary, which an idle session never reaches, so `resume` submits the objective
again itself. It restarts the same objective once, with the same skill and
template expansion a typed prompt gets: a resume of an already-active goal is an
error, so repeating the control cannot duplicate the objective. An ordinary
follow-up afterwards runs on its own text and does not resume the objective.

## Blocked and progress outcomes

`blocked` and `progress` are reported, never inferred. The harness does not read
final-answer wording and does not look for a Git diff, because both are proxies:
an agent that answered the objective read-only made progress without editing a
file, and an agent that repeated itself in prose may not be blocked at all.

`blocked` takes a `reason` naming the missing input, access, or decision. It is
required and never derived.

- Three consecutive reports of the same blocker pause the goal
  (`BlockerThreshold`), and that pause is the last automatic turn.
- `progress` clears the streak. So does `resume`, which is a human deciding to
  try again rather than a fourth report of the same blocker.
- A different blocker starts a new count at one.

### Blocker identity

Two reports are the same blocker when their normalized text matches:
whitespace-collapsed and case-folded, compared after truncation to 240 runes.
Nothing else is folded, because merging differently worded blockers would pause a
goal that has moved on to a new problem. `internal/goal/goal_test.go` pins the normalization and the counts
through the native implementation alias.

## What a pause shows

The report that crosses the threshold returns one notice naming the blocker and
the resume action. Status keeps the blocker and its count, but not the
instruction, so reading status again does not append the same notice. After
`resume` the blocker text stays as the explanation of the pause while the count
returns to zero.

## Status

`/goal`, `/goal show`, `/goal status`, and `/goal get` report the objective, status,
tokens, poke count, and, when one is recorded, the blocker with its consecutive
count. In the TUI, an active goal stays in a compact status below the prompt box,
capped at two rows with an ellipsis when the objective is longer, and lifecycle
commands send a notification. The widget disappears when no goal is active. `/goal help` shows the available controls. `/goal drop`
discards the goal, so the next objective starts with no inherited blocker.

The short form `/goal <objective>` and `/goal set <objective>` preserve the
objective's case and internal whitespace. Control commands reject extra arguments
instead of silently ignoring them. The tool's `get` remains the machine-readable
status interface for headless modes.

## Verification

`scripts/smoke-test-goal-blockers.py` drives the built binary against a loopback
provider. It reports a blocker until the goal pauses, then proves no further
provider request happens until an explicit resume, and covers a read-only progress
report and a changed blocker. `scripts/smoke-test-goal-ui.py` drives both TUI modes
and checks the painted Goal widget, command feedback, aliases, and preserved
objective text. Running
`python3 scripts/smoke-test-goal-interruption.py ./bin/ompig-slim --quota` checks
that a quota error stops provider requests until an explicit resume.
The vendored goal package and built-in tests plus `internal/goalext` tests cover the transition table, the
identity rules, and the notice-once behavior.
