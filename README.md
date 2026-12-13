<p align="center">
  <img src="assets/ompig-banner.svg" alt="OMPi in GO-slim: a native Go coding agent in one binary" width="800">
</p>

<p align="center">
  <a href="https://github.com/tmih06/ompig-slim/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/tmih06/ompig-slim/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="https://github.com/tmih06/ompig-slim/releases"><img alt="Version" src="https://img.shields.io/badge/version-0.3.2-blue?style=flat-square"></a>
  <a href="go.mod"><img alt="Go 1.27" src="https://img.shields.io/github/go-mod/go-version/tmih06/ompig-slim?style=flat-square&logo=go&logoColor=white"></a>
  <img alt="Platforms" src="https://img.shields.io/badge/platforms-linux%20%7C%20macOS%20%7C%20Windows-2ea44f?style=flat-square">
  <a href="https://github.com/MichaelKinsy/PiG"><img alt="PiG pin" src="https://img.shields.io/badge/PiG-v0.7.0-8A2BE2?style=flat-square"></a>
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/github/license/tmih06/ompig-slim?style=flat-square"></a>
  <a href=".github/CONTRIBUTING.md"><img alt="Contributions" src="https://img.shields.io/badge/PRs-discuss%20first-orange?style=flat-square"></a>
</p>

<p align="center">
  A native Go coding agent: <a href="https://github.com/MichaelKinsy/PiG">PiG</a>'s runtime plus a curated set of
  <a href="https://github.com/can1357/oh-my-pi">omp</a>'s features, in one self-contained binary.
</p>

## How it compares

| | **ompig-slim** | [omp](https://github.com/can1357/oh-my-pi) | [pi](https://github.com/earendil-works/pi) |
|---|:--|:--|:--|
| Runtime | one Go binary | Bun + JS + native addon | Node + JS |
| Startup, median | **50 ms** | 1,308 ms | 528 ms |
| Turn, median | **13 ms** | 26 ms | 20 ms |
| Peak RSS | **85 MiB** | 854 MiB | 458 MiB |
| Installed | **84 MB** | 475 MB | 249 MB |
| Config | `~/.pi/agent`, `.pi` | `~/.omp/agent`, `.omp` | `~/.pi/agent`, `.pi` |
| Extensions | TS, Go, Rust, Python, Lisp | TypeScript | TypeScript |
| `todo`, `web_search` | built in | built in | — |
| Subagents, Agent Hub | opt-in | built in | — |
| LSP, debugger | — | built in | — |

<sub>Five 120-turn sessions plus five 12-turn resumes, isolated local mode (no remote broker), Linux x86-64, 8 vCPUs, synthetic loopback model.
Startup/turn/RSS are long-session medians; "installed" adds entrypoint, dependencies, and interpreter.
Baselines: omp 19.5.0, pi 1.9.1. Measures harness overhead, not model quality; feature rows describe
shipped code, not defaults. In a separate five-repetition, 30-task live Muse Ember max comparison,
each harness passed 149/150 trials. Details: [benchmarks/COMPARISON.md](benchmarks/COMPARISON.md).</sub>

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/tmih06/ompig-slim/main/scripts/install.sh | bash
```

Installs to `~/.local/bin/ompig-slim` (Linux and macOS, x64 or arm64), verifies the published SHA-256, and
needs no Go or `sudo`. Pass `--version v0.3.2` to pin a release or `--dir` to install elsewhere.

On native Windows x64 or ARM64, use PowerShell without WSL:

```powershell
Invoke-WebRequest -UseBasicParsing https://raw.githubusercontent.com/tmih06/ompig-slim/main/scripts/install.ps1 -OutFile install.ps1
powershell -NoProfile -ExecutionPolicy Bypass -File .\install.ps1
```

See [native Windows setup](docs/windows.md) for prerequisites and limits. Update with
`ompig-slim update` (`--channel stable|beta`, `--all` for packages, `--models` for catalogs). The beta channel
chooses the newest release from either channel, so a newer stable release is not skipped. Every merge to `main`
publishes a numbered beta for Linux, macOS, and Windows on x64 and ARM64.

From source with Go 1.27+: `make build && ./bin/ompig-slim`, or `make install`.

## Usage

```sh
cd ~/code/thing && ompig-slim    # then /login, or export OPENAI_API_KEY
ompig-slim -p "review this diff" # print one answer and exit
ompig-slim -c                    # continue the last session
ompig-slim --model @review       # run on a saved model role
ompig-slim --help                # every flag
```

Slash commands include `/login` `/model` `/settings` `/usage` `/goal` `/subagents` `/compact` `/tree`
`/fork` `/resume` and `/quit`. See the [usage reference](docs/usage.md) for all commands, shortcuts,
[`/goal`](docs/goal.md), [durable headless mode](docs/durable.md), and the agent-state file other tools can watch,
and [harness setup](docs/harness-setup.md) for MCP servers, skills, prompt templates, extensions, and Pi-compatible config layout.

### Use in T3 Code

ompig-slim implements Pi's RPC mode and presents the pinned upstream Pi version to Pi launchers. In T3 Code, open
**Settings → Providers → Pi**, set **Binary path** to your `ompig-slim` executable (for example
`~/.local/bin/ompig-slim`), and enable Pi. T3 then detects it as Pi and starts it with `--mode rpc`. Accounts,
models, sessions, and extensions use the normal Pi profile layout (`~/.pi/agent` and `.pi`).

`ompig-slim --version` is the Pi-facing probe version. Use `ompig-slim version` for the full ompig-slim/PiG/Pi
identity, or `PIG_VERSION_FORMAT=harness ompig-slim --version` for the ompig-slim release used by self-update.

Install the separate [durable worker extension](docs/nightshift-worker.md) to
report progress or connect a worker to Nightshift. Plain `ompig-slim` does not
load the worker tools.

## Features

- **Prompts:** Attach local images with `@path` in the interactive prompt. Quote paths with spaces.
- **Tools:** `read` (including multi-path array reads), `bash`, `edit`, `write`, `grep`, `find`, `web_search`, `codemode`, `todo`; `bash`, `powershell`, and `codemode` support [background tasks](docs/background-tasks.md) with a combined jobs tree and `Alt+J` hub
- **Models:** ~5,900 IDs across 90 providers, OAuth, API keys, [custom endpoints](docs/custom-models.md), and
  [roles with fallback chains](docs/model-roles.md)
- **Accounts:** multiple accounts per provider with [quota-aware routing](docs/account-routing.md)
- **ACP harnesses:** drive an installed Claude Code, Codex, Antigravity (`agy`), Devin, or OpenCode CLI
  [over the Agent Client Protocol](docs/acp.md) as models in `/model` and roles, with imported
  multi-account rotation for Claude Code and Antigravity
- **Recovery:** [provider-aware retries](docs/provider-recovery.md), quota-reset waits, and visible wait status
- **Subagents:** `new_subagent` with configurable roles, Agent Hub, an [on-demand tree](docs/subagents.md#live-inspection),
  and [explicit child outcomes](docs/subagents.md); `get_subagent_result` claims a running child once
  and delivers the exact full result when it finishes
- **Guardrails:** [loop guard](docs/loop-guard.md) and [streaming rules](docs/streaming-rules.md)
- **Extensions:** TS, Go, Rust, Python, and Lisp; the [Herdr](https://herdr.dev) adapter is installable
- **Sessions:** [pre-compaction scrollback, idle countdowns, and checkpoint details](docs/compaction.md)
- **State:** Pi layout (`~/.pi/agent`, `.pi`), so existing sessions carry over
- **Themes:** `system`/`dark`/`light` built in, [101 optional palettes](themes/README.md), and opt-in [Nerd Font icons](themes/README.md#nerd-font-icons)

Details: [features](docs/features.md). Codemode and other tools run with your user permissions and are not an
OS sandbox. Credentials live unencrypted in local SQLite or the configured broker's vault.

## Remote broker and workspace image

One hosted broker keeps sign-in, settings, model roles, and themes identical across machines and refreshes
OAuth tokens centrally. Inference and tools stay on each client.

```sh
docker run -d --name ompig-broker -p 127.0.0.1:8765:8765 \
  -e OMPIG_BROKER_TOKEN -v ompig-profile:/data \
  ghcr.io/tmih06/ompig-slim-broker:<version>
```

Setup, migration, and limits: [broker setup](docs/remote-broker.md). A small agent
[workspace image](docs/workspace-image.md) is published with each release.

## Development

```sh
make check   # tests and vet, patched PiG library included
make smoke   # PTY and codemode scenarios
make test-harness-bench   # outcome-eval runner tests and task oracle validation
make test-arena-adapter   # Arena adapter fixture and event-accounting tests
make test-terminal-bench-compare   # Terminal-Bench comparison runner tests
make release # build the four platform archives
```

Read [CONTRIBUTING.md](.github/CONTRIBUTING.md) first: the tracked PiG tree carries project-specific patches.
Use `make deps` to restore other dependencies, not `go mod vendor`. Architecture and maintenance guidance
lives in [AGENTS.md](AGENTS.md). Real-model outcome evaluation lives in [docs/harness-bench.md](docs/harness-bench.md);
FrontierHarness Arena/Harbor evaluation lives in [docs/arena.md](docs/arena.md), and the harder Terminal-Bench
harness comparison lives in [docs/terminal-bench.md](docs/terminal-bench.md).

Independent personal project, not an official PiG, Pi, or omp release. MIT. See [LICENSE](LICENSE) and
[NOTICE](NOTICE) for attribution.
