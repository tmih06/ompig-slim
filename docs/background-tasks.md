# Background tasks

`bash`, `powershell`, and `codemode` accept an optional `run_in_background` boolean.
When it is true, the tool starts the same work it would normally run, but returns
immediately with a session-scoped task id instead of blocking the agent until
completion.

```json
{
  "command": "npm test -- --watch=false",
  "timeout": 600,
  "run_in_background": true
}
```

The agent can continue with other work. When the task exits, the session injects a
`<background-task-notification>` steering message containing the task id, status,
and bounded output preview, and starts a follow-up turn. Simultaneous completions
are batched into one notification where possible.

## Inspecting and cancelling tasks

In the interactive TUI, background receipts, task notifications, and `background_task` calls render as
compact cards rather than machine envelopes. Long output previews are folded;
use the normal tool expansion key (`ctrl+o`) to expand them.

While jobs exist, the footer counts them and points to the tree with `↓`. Press
Down on an empty prompt to open the combined tree. Running subagents and
background jobs can appear in their own sections at the same time; Up/Down move
one selection across both sections. A job row shows its id, tool, state, elapsed
time, and command summary. Press Enter on a job, or press `alt+j` at any time,
to open the Background Jobs hub.

The hub is the detailed jobs view. It keeps session history after rows expire
from the tree, ranks running jobs first, and shows each job's command, timing,
state, and a sanitized output preview. Use `j`/`k` or the arrow keys to move,
`x` to cancel the selected running job, and Escape to close. Enter deliberately
does not open another inspector.

The `background_task` tool is registered in sessions that allow built-in tools:

- `{"action":"list"}` lists session tasks and their states.
- `{"action":"output","task_id":"bg_1"}` returns the latest streamed output for a
  running task or consumes the stored result of a finished task.
- `{"action":"cancel","task_id":"bg_1"}` requests cancellation. Cancellation is
  asynchronous; the terminal completion notification still reports the outcome.

A user does not need to write that JSON directly: ask the agent to show running
background tasks or to cancel one by id/description, and it can use the tool.

Do not poll `output` in a loop. Completion is pushed automatically. Use `output`
only when partial output is needed to make a decision before the task finishes.

## Lifecycle and limits

- Background tasks are session-scoped. Closing or replacing the session cancels
  them and waits for their cleanup.
- Escape/aborting the current foreground agent turn does not implicitly cancel a
  deliberately backgrounded task; use `background_task` cancel or close the
  session.
- Shell `timeout` remains the hard process deadline. `codemode` keeps its normal
  sandbox deadline (`timeout_ms` in `// @options`, default five minutes).
- Nested codemode tool calls still run through the normal validation, hook,
  permission, and mutation-queue pipeline.
- Background task records are memory-only. They are not reattached after process
  restart or session resume.

## Print mode

Print mode waits for session background tasks after the primary prompt settles,
including the follow-up turns their notifications trigger. The wait ceiling is
ten minutes by default. Set `OMPIG_PRINT_BG_WAIT_CEILING_MS` to another millisecond
limit, or `0` for no ceiling. When the ceiling expires, print mode warns and the
session close cancels the remaining tasks.

## Current scope

The unified manager is implemented for `bash`, `powershell`, and `codemode`.
Foreground timeout behavior is unchanged: a foreground shell command that reaches
its timeout is still killed rather than automatically promoted. The research and
comparison that motivated this design is in
`docs/research/background-execution-harnesses.md`.
