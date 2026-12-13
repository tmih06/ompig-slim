# Subagents

Subagents are built in but off by default. The `new_subagent` tool (with
`get_subagent_result` and `steer_subagent`), the Agent Hub, and the footer
tree appear only when enabled.

## Quick answers

| Task | Exact action |
|---|---|
| Enable everywhere on this machine | write `{"enabled": true}` to `~/.pi/agent/subagents.json` |
| Enable one project | `/subagents on` in the TUI, or write the project `.pi/subagents.json` |
| Check the state | `/subagents status` in the TUI prints `Subagents enabled=true/false` |
| Disable one project when on globally | `"enabled": false` in that project's `.pi/subagents.json` |
| Change any other setting | same two files; keys in the [settings reference](#settings-reference) |
| Define a custom agent type | Markdown with YAML frontmatter in `.pi/agents/` — see [agent types](#agent-types) |
| Pick models for `@task`/`@smol`/`@slow` | `/model` like any other role — see [model roles](model-roles.md#subagent-roles-and-tools) |

New sessions pick up file changes at startup; `/subagents on`/`off` applies to
the running session immediately.

## Enabling subagents

`/subagents on` in the TUI toggles subagents and `/subagents status` reports
the current state. The toggle persists `enabled` to the project file
`.pi/subagents.json`, so it applies only to the project you ran it in.

Settings layer in this order, each file patching the one before it:

1. built-in defaults (`enabled: false`)
2. `~/.pi/agent/subagents.json` — global, every project on the machine
3. `.pi/subagents.json` in the project — wins over the global file

The files patch rather than replace: `{"enabled": true}` alone enables
subagents and keeps every other default. A project can still opt out with
`"enabled": false` in its own `.pi/subagents.json`.

`enabled` is the only gate. When it is true the session registers the
`new_subagent`, `get_subagent_result`, and `steer_subagent` tools; there is no
CLI flag or environment variable that forces them off.

## Settings reference

Both `subagents.json` files accept these keys; omitted keys keep the default.
Ranges are clamped or reset to the default when out of range.

| Key | Default | Meaning |
|---|---|---|
| `enabled` | `false` | Master switch for the whole subsystem |
| `maxConcurrent` | `10` | Concurrent child agents, 1–1024 |
| `maxConcurrentForeground` | `0` | Cap on foreground children; `0` = unlimited |
| `defaultMaxTurns` | `0` | Turn budget per child; `0` = unlimited |
| `graceTurns` | `5` | Extra turns after the soft turn budget steers the child to wrap up |
| `maxSubagentDepth` | `2` | How deep nested delegation may go, 0–16 |
| `defaultJoinMode` | `smart` | Completion delivery: `async` (each alone), `group` (batched), `smart` (batched only while the parent is idle) |
| `backgroundByDefault` | `true` | Children run in the background unless `run_in_background: false` |
| `schedulingEnabled` | `true` | Cron/interval/one-shot scheduled agents |
| `strictAgentFiles` | `false` | Refuse to spawn when any agent file failed to parse |
| `agentMentions` | `direct` | `@name message` prompts dispatch straight to that agent; `off` disables |
| `rememberAgents` | `true` | Persist agent records in the session file so resume restores them |
| `widgetMode` | `background` | Which children the footer tree lists: `all`, `background`, `off` |
| `outputTranscript` | `true` | Write child transcripts into the session directory |
| `worktreeIsolation` | `true` | `isolated` children work in a git worktree |
| `fallbackSubagent` | unset | Agent type used when a requested type is unknown; `"none"` disables the fallback |
| `toolDescriptionMode` | `compact` | `new_subagent` tool description size: `full`, `compact`, `custom` |
| `reportUsage` | `false` | Report child token usage events |
| `showCost`, `showModel` | `false` | Extra columns in agent rows |

`viewerMarkdown` was removed: the inspector now always uses the root
transcript renderer. Legacy files containing the key are still read, but the key
is ignored.

## Agent types

The `new_subagent` tool exposes `@task`, `@smol`, and `@slow` by default, plus
custom roles tagged `subagent: true`
([model roles](model-roles.md#subagent-roles-and-tools)). `role` is optional
and uses `@task` when visible, otherwise the first visible role; an anonymous
invocation needs no agent file at all. Custom types are Markdown files with
YAML frontmatter, discovered in this order — later files replace earlier
ones with the same `name`, so project types win over global ones:

1. `~/.agents/agents/`
2. `~/.pi/agent/agents/`
3. `<project>/.agents/agents/`
4. `<project>/.pi/agents/`

Minimal example `.pi/agents/reviewer.md`:

```markdown
---
name: reviewer
description: Read-only code review of the current diff
tools: read, grep, find, bash
model: anthropic/claude-sonnet-4-5
max_turns: 30
---
You are a code reviewer. Report findings by severity with file:line
references. Never modify files.
```

The body after the frontmatter is the system prompt. Frontmatter keys:
`name`, `description`, `display_name`, `color`, `tools` (CSV or list),
`disallowed_tools`, `model`, `thinking`, `max_turns`, `inherit_context`,
`run_in_background`, `isolation` (`worktree` or `off`), `memory`
(`user`/`project`/`local`), `allowed_subagents`, `extensions`, `skills`,
`persist_session`, `output_transcript`, `prompt_mode` (`append` = body
extends the inherited parent prompt inside `<agent_instructions>`; `replace`
= body is the system prompt, with only environment scaffolding added),
`enabled` (`false` hides the type). Unknown or disabled types fall back to
`fallbackSubagent` when configured.

Extension tools inherited by a child still run in the owning extension process,
but `getSessionID` and `getSessionFile` inside one of those tool calls report
the child that is executing it, not the root session that loaded the extension.
A child session ID is its subagent record ID, so extension-side audit records
can be correlated with the Agent Hub and `get_subagent_result` while shared
state can still resolve through transcript ancestry.

## Codemode orchestration

There is no model-facing `SubagentWorkflow` tool. Workflow-shaped fan-out,
branching, retries, and fan-in belong in `codemode`: scripts call
`tools.new_subagent(...)` directly, pass `run_in_background: false` when the
script needs the exact result before continuing, use `Promise.all` for
independent branches, and return one compact result. The tool description shown
to the model contains the same contract and a JavaScript example.

A direct foreground `new_subagent` call is still available when one child is
enough. Root `get_subagent_result` intentionally does not wait for completion;
use foreground children inside `codemode` for deterministic orchestration.

## Mentions

A prompt that starts with `@name message` in the TUI dispatches straight to
that agent type (or steers the running agent with that handle) without a
model round-trip. `@main` is reserved. Disable with `"agentMentions": "off"`.

## Verifying configuration

`--print` mode does **not** run built-in slash commands: a
`ompig-slim --print "/subagents status"` prompt goes to the model, which
guesses an answer. To check the effective state, either run the TUI in a PTY
and type `/subagents status`, or read the layering directly: defaults, then
`~/.pi/agent/subagents.json`, then `.pi/subagents.json` in the project. For a
machine-level check run the TUI from a scratch directory so no project file
participates. Scripted PTY examples live in `scripts/smoke-test-*.py`.

# Child result contract

A parent reads a child's result through a short completion notification and
through `get_subagent_result`, which returns the result text plus a machine
readable outcome in the tool details. The outcome is what tells an empty result
that means success from an empty result that means the child never answered.

## Outcomes

`Record.Status` is the persisted field. `Record.Outcome()` derives the outcome
from it, so no caller matches status strings of its own.

| Outcome | Source status | Meaning |
|---|---|---|
| `running` | `queued`, `running`, `scheduled` | Not finished; poll or wait |
| `completed` | `completed`, `steered` | Finished a normal turn |
| `failed` | `error` | Stopped on an error |
| `canceled` | `stopped`, `aborted` | A person or the parent stopped it |
| `exhausted` | `exhausted` | The hard turn budget stopped it |

An unknown status reports `running`, so a record from a newer or hand-edited
file stays pollable instead of reading as a success nobody observed.

`max_turns` is a soft limit. Reaching it steers the child to wrap up and adds
`graceTurns` turns. A child that finishes inside that window reports
`completed`. Only the hard budget, after the grace turns, reports `exhausted`,
and it is distinct from a cancellation so a caller can tell a truncated answer
from a stopped one.

Every reader decides success from the outcome, never from the raw status. A
`steered` child completed, so its text is real: a workflow journals its value,
and a caller that matched the status string alone would discard a finished
answer as an empty success.

Cancelling the parent's own wait is the parent's cancellation. It does not
change the child, does not report an outcome, and does not resubmit work. A
foreground `new_subagent` call that is cancelled hands off to the background instead.

## Retrieval

`get_subagent_result` always returns immediately at root. A finished child
resolves inline with its exact result text, including an intentionally empty
one; it does not prepend status prose, inflate the text with the transcript,
or truncate it. A running child returns a pending receipt instead, and the
exact full result arrives on its own as a completion notification once the
child finishes. `wait` changes nothing at root and stays accepted for
compatibility. A second read while the request is outstanding reports the
request is already pending and does not schedule another delivery. Reading
the terminal result before that notification fires consumes it, so the parent
is never told twice.

In headless `--print` mode, the process waits for pending result deliveries
and their triggered turns before exiting. The tool still returns a pending
receipt immediately. The exact result arrives in a notification turn before
the session ends.

For `failed`, `canceled`, and `exhausted`, the text states the outcome first and
then the partial output, so a bounded read cannot mistake it for a finished
answer:

```text
subagent_outcome: exhausted
partial_output: incomplete, the agent did not finish
Two of the five files are audited.
```

A child with no text reports `partial_output: none`. Partial text is never
invented.

The tool details carry the same facts for a caller that reads structure:

```json
{ "agentId": "agent_ab12", "outcome": "exhausted", "partial": true }
```

`error` holds the failure message when it differs from the result text, which
keeps the existing duplicate-error suppression.

An incomplete child returns an error result, on both the `new_subagent` launch path and
retrieval, so a `failed`, `canceled`, or `exhausted` child reads as a failure in
the tool result itself and not only in its text.

Result tool cards show four wrapped lines by default. Ctrl+O expands the full
result. Folding changes only the transcript display, not the stored result or
the text sent to the model.

A nested agent keeps the synchronous contract: `wait:true` still blocks for its
own child and `wait:false` observes without claiming, because the notification
route delivers to the root parent only.

A resumed child may outlive its own completion notice. A demanded delivery owns
a frozen snapshot of the generation that produced it, so the result a parent
requested still arrives exact even when the record has moved on.

## Notifications

A completion notification keeps its bounded preview. It adds `<outcome>` and,
for incomplete text, `<partial>true</partial>`. The truncation hint still appears
only when the preview is shorter than the result, so a short result never asks
for another retrieval.

A requested full result replaces the preview entirely instead of batching with
siblings. Its envelope adds `<requested>true</requested>`, and the frozen
`<result>` holds exactly the text a terminal read would return.

```xml
<task-notification>
<task-id>agent_ab12</task-id>
<status>exhausted</status>
<outcome>exhausted</outcome>
<summary>Audit the parser</summary>
<result>Two of the five files are audited.</result>
<partial>true</partial>
</task-notification>
```

## Live inspection

The footer reports `N subagents · M working` while eligible records exist;
background jobs receive their own footer count and tree section when present.
Press Down on an empty prompt to open the tree below the status line. Each
subagent row shows `@role name task usage`, with the configured role color. Up
and Down move one highlight across both sections. Enter opens a child's
transcript session or the Background Jobs hub for a job row. Escape or Up on
the first row closes the tree. Alt+A opens the full Agent Hub and Alt+J opens
the Background Jobs hub.

Prompt history keeps its normal Up and Down behavior. After Down restores an
empty draft, another Down opens the tree. The Widget setting controls which
children appear. Completed children remain inspectable. Queued children do not
count as working.

The tree and the footer counts clean up finished children 30 seconds after
they complete; a timer re-renders at the deadline, so they leave without
input. The Agent Hub, the transcript, and `get_subagent_result` still reach
the finished child.

Provider-emitted thinking text streams beneath the child's row and in the
Agent Hub inspector. Opening the child transcript presents it in the same
screen layout as the root conversation: the transcript uses the root user
bubble, assistant Markdown, thinking blocks, and tool cards, with the same
editor frame, footer, scroll keys, and expansion toggle rather than separate
inspector chrome or a separate Markdown mode. The footer's project-directory
position carries the child name and task while the inspector is open. These
views do not reveal reasoning that the provider does not emit.

## Persistence

`Record` persists status, result, and error with the record, so a reload derives
the same outcome. Restoring a record that was still active at save time marks it
`canceled` with `Session ended before the agent completed`, which keeps a crashed
run from reading as success. A terminal failure stays a failure.
