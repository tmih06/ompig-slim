# ACP harnesses

ompig-slim can drive other coding agents through the
[Agent Client Protocol](https://agentclientprotocol.com) (ACP). An installed
harness becomes a provider in `/model`. Its models are the ones the harness
offers to the account it is signed in with, and the harness makes every
request itself. ompig-slim never reads, copies, or stores the harness's
credentials.

Use this when a subscription may only be used through its vendor's own client.
The trade-off is one account per harness: the bridge uses whichever account
the harness CLI is signed in to, so account routing and multiple accounts do
not apply.

## Supported harnesses

| Provider | Harness | Detected when | Started as |
|---|---|---|---|
| `acp-claude` | Claude Code | `claude` is on `PATH` | `claude-agent-acp` if installed, else `npx --yes @agentclientprotocol/claude-agent-acp`, pointed at the installed `claude` through `CLAUDE_CODE_EXECUTABLE` |
| `acp-codex` | Codex | `codex` is on `PATH` | `codex-acp` if installed, else `npx --yes @zed-industries/codex-acp` |
| `acp-agy` | Antigravity | `agy` is on `PATH` | `agy acp` |
| `acp-devin` | Devin | `devin` is on `PATH` | `devin acp` |
| `acp-opencode` | OpenCode | `opencode` is on `PATH` | `opencode acp` |

A harness that is not installed does not appear. Set `OMPIG_ACP_<ID>` (for
example `OMPIG_ACP_CLAUDE="/opt/bin/claude-agent-acp --debug"`) to replace a
harness's ACP command line; the override also makes the harness available
without its CLI on `PATH`.

Sign in with the harness's own CLI (`claude`, `codex login`, `agy`,
`devin auth login`, `opencode auth login`). `/login` does not manage
harness accounts.

## Models and the model manager

`/model` lists detected harnesses in their own **ACP** section of the sidebar.
Harness models work everywhere other models do: the default model, roles
(`@task`, `@smol`, `@slow`, custom roles), fallback chains, `--model
acp-devin/swe-2-1-medium`, and `/model` switches in the middle of a session.

Models come from the harness's ACP session: its model selector (or model list)
and its thought-level selector, which becomes the model's thinking ladder.
Rosters are cached in `acp-models.json` in the agent directory and refreshed
in the background every 12 hours. The first session load on a machine waits
up to 10 seconds for harnesses that were never discovered. **F5** on a harness
in the model manager rediscovers it immediately. Offline mode (`PI_OFFLINE`,
`PIG_OFFLINE`) never starts a harness for discovery.

The model manager shows harness prices as `plan`: the harness bills its own
account. Session stats count the tokens and cost the harness reports; Claude
Code and OpenCode report cost, Devin and Antigravity report tokens only.

## How a turn works

Each pi session (and each subagent) gets its own ACP session in one shared
harness process. The harness runs its own tools with its own permission
model. The bridge grants each permission request once, matching the trust
ompig-slim's own tools have: they run with your OS permissions.

Harness tool calls appear as ordinary tool cards named after their ACP kind:
`Bash`, `Read`, `Edit`, `Delete`, `Move`, `Search`, `Fetch`, `Think`, or
`Tool`. They are recorded in the session as tool calls and results, so
`/session`, `/tree`, export, and resume treat them like any other. They are
never ompig-slim tools: the provider settles them with the harness's own
results, and no model can call them.

Escape interrupts the harness turn with `session/cancel`. A message sent while
the harness is working interrupts its turn and continues with the new input.
If the harness does not end its turn within 15 seconds of a cancel — stuck in
a subprocess it cannot interrupt — its ACP session is abandoned and the next
message replays the transcript into a fresh one. Without this every prompt
would queue behind the wedged turn and never be answered.

## Plan quota

The prompt box quota bar and `/usage` show harness plan limits next to your
other accounts. ACP carries no quota, so each harness CLI is asked directly
with a command that makes no model request. The CLI signs the request in;
ompig-slim never sees its credentials.

| Provider | Source | Windows |
|---|---|---|
| `acp-claude` | Claude Code's `get_usage` control request, with hooks and MCP servers off | 5 hour, 7 day, per-model 7 day |
| `acp-agy` | `agy -p /usage --output-format json` | 5 hour and weekly per model group |
| `acp-devin`, `acp-opencode`, `acp-codex` | none | not shown |

Like other quota, it refreshes every minute while the TUI runs, which starts
those CLIs briefly even when the selected model is not theirs. Offline mode
does not probe. If a CLI is too old to recognize the command, probing stops for
the rest of the process. With several agy model groups, `/usage` lists them
all and the prompt bar shows the first.

## Switching models and resuming

The bridge tracks which transcript messages each harness session has seen:

- **Same harness, another model:** the harness switches model in place
  (`session/set_config_option` or `session/set_model`) and keeps its context.
- **Another harness or another provider:** turns the harness did not see are
  sent once, as a `<conversation_history>` block before the next message.
- **Resume, compaction, or `/tree` navigation:** when the transcript no
  longer contains a message the harness received, the bridge starts a new ACP
  session and replays the current transcript, so the harness never acts on a
  branch you left.

Each harness manages its own context window. Idle compaction is disabled for
harness models; regular compaction still applies to the pi transcript.
ompig-slim's own tools, system prompt, todo list, and subagent tools are not
available to a harness: it uses its own. A harness model can still be a
subagent role, and it runs that task with its own tools.

## Limits

- One signed-in account per harness; no account routing or quota waits.
- Subagent workflows that require `StructuredOutput` need a non-harness model.
- Codex support depends on the `codex-acp` adapter, which the Codex CLI does
  not ship.
- The first Claude Code or Codex request on a machine may wait while `npx`
  downloads the adapter.
