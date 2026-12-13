# Harness setup

`ompig-slim` is built on PiG and is Pi-compatible: it uses Pi's configuration layout, resource formats, and package conventions, plus `ompig-slim`-specific extensions.

## Config directories and trust

- **Global agent dir:** `~/.pi/agent/` (override with `OMPIG_SLIM_CODING_AGENT_DIR`; `PIG_HOME` overrides `~/.pi` for library/state assets; `OMPIG_SLIM_CODING_AGENT_SESSION_DIR` overrides session storage).
- **Project dir:** `.pi/` in the workspace root. Project-local settings, MCP servers, extensions, skills, prompts, and context files apply only when the project is trusted (`--approve` / `-a` to trust, `--no-approve` / `-na` to ignore).

| Path (under `~/.pi/agent/` or `.pi/`) | Purpose |
|---|---|
| `settings.json` | Global or project settings (edited interactively via `/settings` or `ompig-slim config [-l]`) |
| `keybindings.json` | Global shortcut overrides (`~/.pi/agent/keybindings.json`, inspect via `/hotkeys`) |
| `mcp.json` | MCP servers (`mcpServers` map); project entries can add, replace, or override global entries |
| `models.json` / `models.yml` | Custom providers and endpoints (see [custom-models.md](custom-models.md)) |
| `skills/<name>/SKILL.md` | Reusable Agent Skills (also discovered in `~/.agents/skills/` and ancestor `.agents/skills/`) |
| `prompts/<name>.md` | Slash-command prompt templates invoked as `/<name> [args]` |
| `extensions/` | Auto-discovered extensions (`.ts`/`.js` files or subdirectories with `index.ts`/`index.js`/manifest) |
| `themes/*.json` | Custom color themes (see [../themes/README.md](../themes/README.md)) |
| `rules/*.md` | Custom streaming rules (see [streaming-rules.md](streaming-rules.md)) |
| `AGENTS.md` / `CLAUDE.md` | Global (`~/.pi/agent/`) and ancestor project instructions (`AGENTS.override.md` overrides same dir) |

After editing skills, prompt templates, extensions, themes, or keybindings during an interactive session, run `/reload`.

## MCP servers

Prefer the CLI so entries are validated and OAuth sign-in can run immediately:

```sh
ompig-slim mcp add <name> [options] -- <command> [args...]   # stdio server (global)
ompig-slim mcp add <name> -l --url https://example.com/mcp   # streamable HTTP server (.pi/mcp.json)
ompig-slim mcp list [--json]                                 # verify connections, tools, errors
ompig-slim mcp login <name> [-l]                             # browser OAuth sign-in
ompig-slim mcp logout <name> [-l]
ompig-slim mcp remove <name> [-l]
```

Run `ompig-slim mcp --help` for all flags (`--env`, `--cwd`, `--header`, `--bearer-token-env-var`, `--exposure`, `--description`, `--oauth-*`).

Manual `mcp.json` format (compatible with standard `mcpServers` configs):

```json
{
  "autoEnableCodemode": true,
  "mcpServers": {
    "local-tool": {
      "command": "npx",
      "args": ["-y", "@example/mcp-server"],
      "env": { "API_KEY": "${EXAMPLE_API_KEY}" },
      "exposure": "codemode",
      "description": "One-sentence summary shown in system prompt and tool search"
    },
    "remote-api": {
      "url": "https://api.example.com/mcp",
      "headers": { "Authorization": "Bearer ${API_TOKEN}" },
      "exposure": "direct"
    }
  }
}
```

Key rules:
- `exposure` controls how the model reaches tools: `codemode` (default; called via `codemode` scripts), `deferred` (loaded on demand via `tool_search`), `direct` (declared directly), or `hidden`. Per-tool overrides go in `toolExposure` (`"tool_name"` or `"prefix_*"`).
- `env`, `headers`, and `oauth.clientSecret` support `${ENV_VAR}` and `!command` expansion.
- HTTP servers without an `Authorization` header use OAuth on `401` (sign in with `ompig-slim mcp login` or `/mcp`). Global `mcp.json` may also use `"auth": { "provider": "<provider>" }` to reuse a `/login` token over HTTPS (not allowed in project `mcp.json`).
- A project `.pi/mcp.json` entry without `command`, `url`, or `type` overrides only `enabled`, `exposure`, or `toolExposure` on the matching global server (e.g. `{ "enabled": false }`).
- Disable MCP for one run with `--no-mcp`.

## Skills

Skills follow the Agent Skills format and are discovered from:
1. `~/.pi/agent/skills/` and `~/.agents/skills/` (global)
2. `.pi/skills/` and ancestor `.agents/skills/` up to the git root (trusted project)
3. Installed packages or `--skill <path>` (`--no-skills` disables discovery)

Create `<skills-dir>/<name>/SKILL.md` (or a top-level `<skills-dir>/<name>.md`):

```markdown
---
name: my-skill
description: When to load this skill and what task it covers.
---

Instructions for the agent. Reference sibling scripts or docs relative to this directory.
```

Validation rules:
- `name`: lowercase `a-z`, `0-9`, and single hyphens only (`^[a-z0-9-]+$`), max 64 chars, no leading/trailing/consecutive hyphens.
- `description`: required for automatic model discovery (max 1024 chars).
- Optional `disable-model-invocation: true`: hides the skill from automatic discovery while keeping `/skill:<name>` available.

Invoke explicitly in prompts or `/goal` with `/skill:<name>`.

## Prompt templates

Put Markdown files in `~/.pi/agent/prompts/<name>.md` or `.pi/prompts/<name>.md` (or pass `--prompt-template <path>`). The filename stem becomes `/<name>`:

```markdown
---
description: Short description shown in slash-command autocomplete
argument-hint: <target> [extra]
---

Review $1 focusing on ${2:-correctness}. Full args: $ARGUMENTS
```

Supported substitutions: `$1`..`$N`, `${N:-default}`, `$ARGUMENTS` / `$@`, `${@:-default}`, `${@:N}`, and `${@:N:L}`.

## Extensions and packages

`ompig-slim` runs Pi TypeScript/JavaScript extensions and native Go, Rust, Python, and Lisp extensions:

- **Auto-discovered:** `~/.pi/agent/extensions/` and `.pi/extensions/` (`*.ts`, `*.js`, or subdirectories with `index.ts`, `index.js`, or a manifest). Pass `-e <path>` for one-off loads (`--no-extensions` disables discovery).
- **Scaffold a native extension:** `ompig-slim extension init <path> [--lang go|python|rust|lisp]` (builds against the staged SDK; see `ompig-slim extension init --help`).
- **Install/manage Pi packages** (extensions, skills, prompts, themes):
  ```sh
  ompig-slim install npm:@scope/pkg [-l]        # or git:..., https://..., ./local/path
  ompig-slim install --validate-only ./my-ext   # validate/build without installing
  ompig-slim remove <source> [-l]
  ompig-slim list
  ompig-slim config [-l]                        # interactive resource toggle TUI
  ompig-slim update --extensions                # or --all / --models / --self
  ```
- A package's `package.json` may declare `"pi": { "extensions": [...], "skills": [...], "prompts": [...], "themes": [...] }` or rely on standard directory auto-discovery.

## Settings, keybindings, themes, and rules

- **Settings:** `~/.pi/agent/settings.json` (global) and `.pi/settings.json` (project). Use `/settings` in TUI or edit JSON directly.
- **Keybindings:** `~/.pi/agent/keybindings.json` maps action IDs (e.g. `app.model.select`, `app.model.cycleForward`, `app.interrupt`, `app.agents.hub`) to key chords or arrays of chords. Run `/hotkeys` to inspect active bindings.
- **Themes:** Built-in `system`, `dark`, and `light`; install optional palettes into `~/.pi/agent/themes/*.json` or test with `--theme <file> --use-theme <name>` (see [../themes/README.md](../themes/README.md)).
- **Streaming rules:** Place custom Markdown rules with regex `condition` and `scope` frontmatter in `.pi/rules/*.md` or `~/.pi/agent/rules/*.md` (see [streaming-rules.md](streaming-rules.md)).

## Further documentation

All `ompig-slim` docs live under `docs/` in `https://github.com/tmih06/ompig-slim` (raw Markdown: `https://raw.githubusercontent.com/tmih06/ompig-slim/main/docs/<file>`):

- [usage.md](usage.md) — CLI flags, slash commands, shortcuts, agent-state file, Herdr adapter
- [features.md](features.md) — full feature overview
- [custom-models.md](custom-models.md) — custom providers/endpoints (`models.json` / `models.yml`)
- [model-roles.md](model-roles.md) — persistent roles (`@task`, `@smol`, `@slow`, `judge`, `compaction`) and fallback chains
- [custom-agent-roles.md](custom-agent-roles.md) — role system prompts and subagent visibility
- [account-routing.md](account-routing.md) — multi-account OAuth/API-key routing
- [provider-recovery.md](provider-recovery.md) — retry and quota-wait recovery behavior
- [model-discovery.md](model-discovery.md) — live catalog refresh and `--offline`
- [remote-broker.md](remote-broker.md) — hosted credential and profile broker (`ompig-slim broker --help`)
- [streaming-rules.md](streaming-rules.md) — bundled and custom streaming rules
- [subagents.md](subagents.md) — enabling and configuring `new_subagent`, agent types, settings reference, child result contract
- [tool-selection.md](tool-selection.md) — `--tools`, `--exclude-tools`, MCP exposure interaction
- [compaction.md](compaction.md) — transcript history and idle compaction settings
- [goal.md](goal.md) — `/goal` autonomous mode contract
- [durable.md](durable.md) — `ompig-slim durable` headless crash-recoverable workdesks
- [windows.md](windows.md) — native Windows setup and limits

For deep Pi/PiG extension SDK APIs and examples not covered here, refer to PiG (`https://github.com/MichaelKinsy/PiG`, `https://pi-in-go.dev/docs/latest`) or upstream Pi (`https://pi.dev/docs/latest`).
