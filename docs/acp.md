# ACP harnesses

ompig-slim can drive other coding agents through the
[Agent Client Protocol](https://agentclientprotocol.com) (ACP). An installed
harness becomes a provider in `/model`. Its models are the ones the harness
offers, and the harness makes every model request itself. ompig-slim never
uses harness credentials for a direct model API call.

Use this when a subscription may only be used through its vendor's own client.
Claude Code and Antigravity (`agy`) also support imported multi-account pools:
the harness CLI remains the authentication and token-refresh owner, while
ompig-slim keeps a private copy of each account's harness profile so requests
and quota probes can be routed to the chosen account.

## Supported harnesses

| Provider | Harness | Detected when | Started as | Imported accounts |
|---|---|---|---|---|
| `acp-claude` | Claude Code | `claude` is on `PATH` | `claude-agent-acp` if installed, else `npx --yes @agentclientprotocol/claude-agent-acp`, pointed at the installed `claude` through `CLAUDE_CODE_EXECUTABLE` | yes |
| `acp-codex` | Codex | `codex` is on `PATH` | `codex-acp` if installed, else `npx --yes @zed-industries/codex-acp` | no |
| `acp-agy` | Antigravity | `agy` is on `PATH` | `agy acp` | yes |
| `acp-devin` | Devin | `devin` is on `PATH` | `devin acp` | no |
| `acp-opencode` | OpenCode | `opencode` is on `PATH` | `opencode acp` | no |

A harness that is not installed does not appear. Set `OMPIG_ACP_<ID>` (for
example `OMPIG_ACP_CLAUDE="/opt/bin/claude-agent-acp --debug"`) to replace a
harness's ACP command line; the override also makes the harness available
without its CLI on `PATH`.

## Sign-in and imported accounts

Without an imported account, a harness uses whichever account its CLI is
signed in to. That ambient sign-in remains the fallback for every harness.

For Claude Code and Antigravity, `/login` can import the CLI's current
sign-in. Switch the harness CLI to the account you want with its own UI, then
run `/login` in ompig-slim and choose the harness's **Import current sign-in**
method. Repeat that procedure for each account. Import copies only the small
harness-owned profile files needed to reproduce that sign-in; it does not
perform a browser flow in ompig-slim.

The credential store row contains identity and routing metadata only: account
id or email, plan metadata when available, and the location of the profile
copy. It deliberately contains no access token, refresh token, or expiry for
ompig-slim to refresh. Token bytes stay in the harness-native files inside
`acp-accounts/<harness>/<account-digest>` under the agent directory. Those
directories and files are private to the OS user. ompig-slim starts the
harness with that directory as its profile; the harness reads and refreshes
its own token files there.

Re-importing an account refreshes its copied files in place: harness session
state inside the profile is preserved, and any running harness process for
that account is retired first so it cannot write its older in-memory token
back over the import. The copy is a two-phase transaction: ompig-slim opens a
private rollback marker before changing credential files, discards that marker
only after the credential row exists, and restores the previous files when the
row is not committed. The next request starts a fresh harness process on the
new copy.

Harness-specific import requirements:

- **Claude Code** imports file-backed `.credentials.json`, plus `.claude.json`,
  `settings.json`, and `CLAUDE.md` when present. It honors
  `CLAUDE_CONFIG_DIR` and `CLAUDE_SECURESTORAGE_CONFIG_DIR` while locating the
  current sign-in. macOS secure-storage/keychain credentials are not directly
  importable; sign in with a file-backed `CLAUDE_CONFIG_DIR` first. At launch,
  both variables are pinned to the imported profile so a user-wide secure
  storage setting cannot make the process escape its routed account.
- **Antigravity** imports `antigravity-cli/antigravity-oauth-token` and its
  small settings/cache files. Because agy's OS keyring is machine-global,
  imported accounts always use agy's file token storage. Import honors
  `GEMINI_CONFIG_DIR`; `OMPIG_ACP_AGY_DIR` can point at a nonstandard gemini
  directory. At launch the ACP server receives `--gemini-dir` and
  file-storage environment overrides.

Once at least one account row exists for a harness, requests no longer silently
use the ambient CLI sign-in. The account pool is explicit: if a routed row
disappears, the request fails instead of falling back to another account.

## Account routing and rotation

Each account gets its own harness ACP process. A pi session is sticky to the
account that answered it. If quota preflight or the harness rejects that
account before any answer content was emitted, ompig-slim rotates to another
eligible imported account and continues the conversation there. Rotation opens
a fresh ACP session seeded from the pi transcript, so the new account is not
expected to share the old account's harness-side conversation state.

A failure after content was already emitted is not replayed on another account;
replaying it would duplicate partial work. A continuation failure after the
harness accepted tool work is likewise terminal even when this stream emitted
no visible content, because a sibling account cannot know whether that work
ran. Quota reports are account-scoped, so an exhausted account can often be
skipped before the request starts. Model-scoped exhaustion blocks only that
Claude family or Antigravity model group; shared account/session exhaustion
still blocks the whole account. When all eligible accounts are exhausted or
blocked, the error reports the earliest known quota reset rather than
substituting the ambient sign-in.

Model rosters are discovered from the harness's current ambient session and
are shared by the provider. Routing uses quota and machine-local profile
validity, but does not yet rediscover a separate model catalog for every
imported account.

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

Each pi session (and each subagent) gets its own ACP session in the harness
process for the routed account. The ACP `cwd` is that owning session or
subagent workspace, so worktree-isolated subagents do not accidentally edit
the parent checkout. The harness runs its own tools with its own permission
model. The bridge grants each permission request once, matching the trust
ompig-slim's own tools have: they run with your OS permissions. It never
chooses `allow_always` or another standing approval silently.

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
with a command that makes no model request. For imported accounts the same
CLI runs against that account's isolated profile. The CLI signs the request
in; ompig-slim never uses the tokens itself.

| Provider | Source | Windows |
|---|---|---|
| `acp-claude` | Claude Code's `get_usage` control request, with hooks and MCP servers off | 5 hour, 7 day, per-model 7 day |
| `acp-agy` | `agy -p /usage --output-format json` | 5 hour and weekly per model group |
| `acp-devin`, `acp-opencode`, `acp-codex` | none | not shown |

Like other quota, it refreshes every minute while the TUI runs, which starts
those CLIs briefly even when the selected model is not theirs. With imported
accounts, each stored account is probed separately and `/usage` labels the
results by account. Offline mode does not probe. If a CLI is too old to
recognize the command, probing stops for the rest of the process. With several
agy model groups, `/usage` lists them all and the prompt bar follows the group
matching the selected model.

## Broker synchronization and machine-local profiles

ACP account rows can synchronize through a remote broker like other credential
metadata, but the harness profile copies do not: they contain live tokens and
remain machine-local files. A row synchronized to another machine is visible
but unusable there until that machine performs its own `/login` import. Such a
row is skipped during routing rather than blocking the machine that does hold
the profile.

Deleting an account locally or through the broker stops its harness processes
and removes the matching profile copy. Broker snapshots also reconcile
machines: when another client deletes the account row, the orphaned complete
profile is removed locally. Very recent or incomplete copies are left through
the import commit window so reconciliation cannot delete an import whose
credential row is still being saved.

## Switching models and resuming

The bridge tracks which transcript messages each harness session has seen:

- **Same harness, another model:** the harness switches model in place
  (`session/set_config_option` or `session/set_model`) and keeps its context.
- **Another account of the same harness:** the ACP session is reset and the
  transcript is replayed into the account's own harness process.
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
subagent role, and it runs that task with its own tools. Harness processes and
quota probes receive the ordinary process environment minus credential-like
variables (`*_API_KEY`, tokens, secrets, passwords and similar); account
isolation variables are then applied explicitly. This keeps one routed harness
from inheriting unrelated provider or broker credentials. Shutdown owns the
whole harness process tree, so a wedged adapter cannot leave a child holding
the ACP process open.

## Platform support

The bridge, import, and isolation code is platform-neutral Go and builds for
Linux, macOS, and Windows like the rest of ompig-slim. End-to-end behavior
has been exercised interactively on Linux. On macOS, Claude import requires a
file-backed `CLAUDE_CONFIG_DIR` because keychain credentials cannot be copied.
On Windows, behavior depends on each harness CLI's own ACP implementation and
has not been exercised; symlink and file-permission semantics follow the
platform adaptations used throughout ompig-slim.

## Limits

- Imported multi-account pools are implemented for Claude Code and
  Antigravity only. Codex, Devin, and OpenCode use their ambient CLI sign-in.
  Harnesses do not inherit API-key or token environment variables from
  ompig-slim, so an environment-only sign-in belongs in the harness's own
  persistent profile or an explicit `OMPIG_ACP_<ID>` wrapper.
- Token refresh remains harness-owned. Using the same imported account
  simultaneously in two ompig-slim instances, or in the original harness CLI,
  can race a rotating refresh token because those harness processes do not
  share ompig-slim's import transaction.
- Rotation cannot replay a failure after answer content or accepted harness
  tool work, even when that work had no visible stream content.
- Model rosters are not yet probed separately for every imported account.
- Claude imports require file-backed credentials; OS keychain/secure-storage
  credentials cannot be copied portably.
- Antigravity import and routing depend on agy's file token storage escape
  hatches, which may change in future agy versions.
- Subagent workflows that require `StructuredOutput` need a non-harness model.
- Codex support depends on the `codex-acp` adapter, which the Codex CLI does
  not ship.
- The first Claude Code or Codex request on a machine may wait while `npx`
  downloads the adapter.
