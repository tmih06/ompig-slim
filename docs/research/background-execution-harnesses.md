# Non-Blocking & Background Tool Execution in Coding-Agent Harnesses

Primary-source comparative analysis of **Claude Code**, **OpenAI Codex CLI**, and **OpenCode**, followed by concrete design recommendations for **`tmih06/ompig-slim`** (including backgroundable **Code Mode** and unified non-blocking execution).

**Primary sources pinned for this report:**
- **Claude Code:** Official documentation at `code.claude.com/docs/en/{tools-reference,interactive-mode,sub-agents,headless,env-vars,code-mode,agent-view}` and Anthropic Platform API docs at `platform.claude.com/docs/en/agents-and-tools/tool-use/make-tool-calls-async` (inspected 2026-12-11).
- **OpenAI Codex CLI:** `github.com/openai/codex` @ `84177a70b8a71f94b67f711dcde83e76773c7005`.
- **OpenCode:** `github.com/anomalyco/opencode` @ `51ad7bc5a60c612fdc4a49b0c68349e08ba9e750`.
- **ompig-slim / PiG:** Local checkout `/home/ubuntu/repos/ompig-slim` (vendored PiG v0.7.0).

---

## 1. Executive Comparison Matrix

| Dimension | Claude Code | OpenAI Codex CLI (`84177a70`) | OpenCode (`51ad7bc5`) |
|---|---|---|---|
| **Core Paradigm** | Push-based background tasks (`Bash`, `Agent`, `Monitor`) + file-backed output | Yield-based persistent PTYs (`exec_command` + `write_stdin` polling); push notifications for subagents | Unified durable `Job` substrate (`shell`, `codemode`, `subagent`, `image`, `video`) with SQLite outbox + synthetic inbox notifications |
| **Tool Schema / API** | `Bash`/`PowerShell` (`run_in_background`, `timeout`), `TaskStop`, `Monitor` (line/WS watcher), `Agent` (background by default), `REPL` (experimental Code Mode). `TaskOutput` **removed in v2.1.277** (use `Read` on output file). API also offers `wait_20261101` + `running` results | `exec_command` (`cmd`, `yield_time_ms`, `max_output_tokens`, `tty`) + `write_stdin` (`session_id`, `chars`, `yield_time_ms`). No `background: bool`; any command outliving `yield_time_ms` returns `session_id`. Both tools exposed in `code_mode` | `shell` (`command`, `workdir`, `timeout`, `background`), `codemode` (`timeout`, `background` under `full_codemode`), `cancel` tool. Nested `shell` inside Code Mode omits `background` (`CodeModeInput`) |
| **Auto-Backgrounding** | Yes: foreground `Bash` hitting timeout moves to background (unless command starts with `sleep`); `Ctrl+B` (2x in tmux) backgrounds active shell/agent. Disabled by `CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1` or `--bare` | Implicit on every call: `exec_command` waits up to `yield_time_ms` (250–30,000 ms; 10,000 ms floor on Windows), then yields `session_id` | Yes: foreground `shell` and `codemode` move to background on timeout (default `2m`); interactive `jobs.backgroundAll({ sessionID })` |
| **Code Mode Backgrounding** | Experimental `REPL` tool runs JS in-session; no documented `REPL`-specific backgrounding yet | Out-of-process gRPC host (`ProcessOwnedGrpcCodeModeSessionProvider`, 5s `HOST_IDLE_GRACE`); scripts can call `exec_command`/`write_stdin` directly | **First-class (`codemode/job.ts`)**: outer script is a `Job` (`cm_<id>`) that auto-backgrounds after 2m or immediately with `background: true`; `Job.BlockingParent` keeps nested tool calls synchronous (10m default / 2h max shell timeout) |
| **Process Lifecycle** | Per-command process; cleaned up on exit unless session itself is backgrounded (`claude agents`) | `UnifiedExecProcessManager` (`ProcessStore` map of `i32 -> ProcessEntry`) over local PTY (`ExecCommandSession`) or remote `ExecServer` | Local shells run inside `PersistentPty` process daemon (`shell.ts`) to survive server restarts (`handoffPrepared`, `ShellTool.reattach`) |
| **Output Buffering & Spill** | Written to disk file (read via `Read`); `BASH_MAX_OUTPUT_LENGTH` default 30k chars (max 150k). **Hard 5 GB cap** kills task with stderr note | In-memory dual `HeadTailBuffer<1 MiB>` (`pending` + `transcript`), truncated to `DEFAULT_MAX_OUTPUT_TOKENS` (10k tokens). No disk spill. UI deltas capped at 8,192 B on UTF-8 boundaries | Combined stdout+stderr streamed to file (`~/.cache/opencode/shell/<id>.out`); bounded tail + `fullOutputPath` returned. Remote reads capped at `MAX_RESULT_BYTES` (64 MiB). 7-day file retention sweep; Code Mode file outputs saved to disk instead of base64 |
| **Cancellation & Timeout** | `BASH_DEFAULT_TIMEOUT_MS` (2m), `BASH_MAX_TIMEOUT_MS` (10m); unattended bg limit 2h (v2.1.285+); `TaskStop`, `/tasks`, `Ctrl+X Ctrl+K`; `CLAUDE_CODE_TOOL_MEMORY_LIMIT`; OS critical memory pressure kills idle tasks after 30m | `CancellationToken` per call/process; `write_stdin` empty poll waits 5s–300s (`DEFAULT_MAX_BACKGROUND_TERMINAL_TIMEOUT_MS`); `terminate_process` / `terminate_all_processes(graceful)` | Foreground timeout -> background; background timeout -> `shell.stop(id, "timeout")`. Graceful `SIGTERM`, then `SIGKILL` after `STOP_GRACE = 3s` (uninterruptible). `quiet: true` cancel suppresses notice |
| **Completion Notification** | Push-based: completion wakes a new turn; `Monitor` streams each output line as a transcript event | **Shells:** model polls via `write_stdin` (`exit_watcher` only emits `ExecCommandEnd` UI/protocol event). **Subagents:** push via `agent/control/completion.rs` (`SubagentNotification`, `trigger_turn`) | Push-based: `Session.synthetic({ id: notificationID })` writes `<background-result kind="..." id="..." state="...">` into SQLite `SessionInboxTable`, waking `SessionRunner.drain` |
| **Batching / Coalescing** | Turns triggered per event/completion (`Monitor` emits per line) | N/A for polled shells; subagent mailbox/queue in `agent/control.rs` | `SessionInbox.boundary` drains queued synthetic/steer items at step (`steer`) and idle (`input`) boundaries; idempotent by `notificationID` |
| **Persistence & Resume** | Tasks die on CLI exit; persist only while background session (`claude agents`) stays alive | Local PTYs terminated on session shutdown; remote `ExecServer` processes reattachable while alive | SQLite `JobTable` durable outbox + `PersistentPty` daemon survive planned server restarts; `ShellTool.reattach` and `CodeModeJob.resume` re-bind jobs with deterministic `notificationID` |
| **Headless Behavior** | `claude -p` waits after turn + stdin close for bg commands (exempt from idle cap), subagents, `Monitor` (5m default), `/loop`; idle cap `CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS` (default 10m; `0` = unlimited). Does not wait for MCP bg work. `SIGTERM` -> exit 143 + kill Bash trees | Session shutdown calls `terminate_all_processes`; `codex exec` runs turn to completion and tears down local PTYs | `SessionBackground.outstanding(jobs, store, sessionID, active)` walks session descendant tree; `push/watcher.ts` waits for running subagents but not dev-server shells |
| **Concurrency Limits** | Not publicly documented (memory/output caps enforced instead) | `MAX_UNIFIED_EXEC_PROCESSES = 64` soft cap with LRU pruning protecting 8 most-recently-used (`take(8)`), preferring exited entries and skipping locked ones | `EXITED_LIMIT = 25` shells in memory (`retain` pin bypasses cap until read); `COMPLETED_LIMIT = 25` in `job.ts`; `REMOTE_SWEEP_LIMIT = 250` |
| **Platform / Process-Group Cleanup** | macOS/Linux kills even detached descendants (`setsid`, `timeout`) on `/tasks` stop or exit | Unix `setsid`/`setpgid(0,0)`, Linux `PR_SET_PDEATHSIG(SIGTERM)` + `pidfd`, macOS per-member fallback on `EPERM`, Windows Job Objects (`codex-rs/utils/pty/src/{process_group,linux_process_group,win/job}.rs`) | `detached: process.platform !== "win32"` + `forceKillAfter: 3s` (`shell.ts:1171-1172`); per-runtime PTY bindings (`pty.bun.ts`, `pty.node.ts`) |

---

## 2. Deep-Dive Highlights by Harness

### 2.1 Claude Code
- **Anti-polling evolution:** Claude Code originally had `BashOutput`/`TaskOutput`, then **removed `TaskOutput` in v2.1.277** (`code.claude.com/docs/en/tools-reference`). Instead, background tasks stream to a file on disk and Claude uses `Read` only when inspecting partial output, while relying on push wakeups on completion.
- **Event-driven streaming (`Monitor` tool, v2.1.98):** Bridges the gap between one-shot background commands and polling loops by letting Claude run a watcher script or WebSocket whose output lines arrive as transcript events (5m default, 30m max, 10m in `-p`).
- **Safety rails for runaway tasks:** Hard 5 GB output termination, optional Linux/WSL memory cap (`CLAUDE_CODE_TOOL_MEMORY_LIMIT`), OS critical memory-pressure reaping after 30m idle, and `sleep` exemption from auto-backgrounding (preventing a model's `sleep 120` poll hack from spawning background tasks).
- **API-level async tools (`wait_20261101`):** Separately from Claude Code's harness tools, Anthropic's Messages API (`platform.claude.com/docs/en/agents-and-tools/tool-use/make-tool-calls-async`) defines a protocol-native `running` tool result + `wait` tool (`max_wait_seconds`) + late results—useful if `ompig-slim` ever adopts native provider async tool semantics, though harness-level push notifications remain provider-agnostic.

### 2.2 OpenAI Codex CLI (`84177a70`)
- **Unified yield-based execution (`codex-rs/core/src/unified_exec/`):** Rather than a boolean `background` parameter, `exec_command` always spawns a PTY (`process.rs`) and collects output until `yield_time_ms` (`process_manager.rs:collect_output_until_deadline`). Fast commands exit and return normally; slow commands yield a `session_id` plus initial output, and the model interacts/polls via `write_stdin`.
- **Bounded memory & graceful draining:** `OutputBuffers` (`process.rs:47-57`) maintains dual 1 MiB `HeadTailBuffer`s (`pending` for model polling, `transcript` for completion) under one mutex so cancellation cannot split updates. `async_watcher.rs` streams UTF-8-aligned `ExecCommandOutputDelta` frames (<= 8 KiB) and waits `TRAILING_OUTPUT_GRACE` (100 ms) after exit before emitting `ExecCommandEnd`.
- **Smart LRU eviction (`process_manager.rs:1840-1911`):** At `MAX_UNIFIED_EXEC_PROCESSES = 64`, `prune_processes_if_needed` protects the 8 most-recently-used sessions, evicts exited sessions before live ones, and skips any process currently holding `interaction_lock`.
- **Best-in-class OS cleanup (`codex-rs/utils/pty/src/`):** Combines `setpgid(0,0)` / `setsid()`, Linux `PR_SET_PDEATHSIG(SIGTERM)` with `getppid()` race check + `pidfd`, macOS per-member fallback, and Windows Job Objects (`win/job.rs`).

### 2.3 OpenCode (`51ad7bc5`)
- **Single `Job` abstraction for all blocking tools (`packages/core/src/job.ts`):** Shells, Code Mode scripts, subagents, and image/video generators all register in one `Job` service backed by SQLite (`JobTable`) and a typed `RecoverySchema` (`job/recovery.ts`).
- **How OpenCode solves Code Mode backgrounding (`packages/core/src/codemode/job.ts`):**
  1. `CodeModeJob.execute` wraps the entire script execution in a `Job` (`cm_<id>`), setting `Job.BlockingParent = id` in Effect context.
  2. Nested `shell` calls inside Code Mode use `CodeModeInput` (`tool/plugin/shell.ts:88-95`), which **omits `background`** and uses a 10m default / 2h max timeout that throws on expiry rather than backgrounding independently.
  3. The outer Code Mode call blocks up to `BLOCK_TIMEOUT = 2 minutes` (or 0 if `background: true`), then calls `jobs.background(id)`, returns a receipt immediately (`Script cm_... is still running...`), and forks `deliver(...)` to inject `<background-result kind="codemode" id="..." state="...">` into `SessionInboxTable` upon completion.
  4. Binary/file outputs from a backgrounded script are saved to disk (`output.save`) and referenced by path rather than base64-inlined into the synthetic message (`codemode/job.ts:160-175`).
- **Durable restart handoff:** `PersistentPty` keeps local shell processes alive across planned server restarts (`ShellTool.reattach`), and `CodeModeJob.resume` re-attaches saved scripts with deterministic `notificationID = msg_<runID>` (`codemode/job.ts:36`) so at-most-once inbox admission holds across crashes.

---

## 3. Existing Foundations in `tmih06/ompig-slim`

Inspecting `/home/ubuntu/repos/ompig-slim` and vendored PiG reveals that most low-level building blocks already exist:
1. **Shell execution & process-group cleanup:** `vendor/github.com/MichaelKinsy/PiG/internal/codingagent/tools/shell_tool.go` (`defaultShellTimeoutSeconds = 120.0`), `output_accumulator.go` (streaming UTF-8 head+tail bounded memory + temp-file spill with `FullOutputPath`), `bash_group_unix.go` (`Setpgid: true`, macOS `SIGSTOP`→`SIGKILL` group kill, Linux group `SIGKILL`), and `bash_group_windows.go` (`jobgroup.Suspend` + `taskkill /T` + `TerminateJobObject` + `WaitForSingleObject` per member).
2. **Non-blocking & deterministic Code Mode runtime:** `vendor/github.com/MichaelKinsy/PiG/codemode/run.go` (`Sandbox.Start`) **already launches scripts asynchronously** and returns `*Run` (`Run.Result()`, `Run.Finished()`, plus deterministic replay via `StartedAt`, `Seed`, and `Deliver(seq, now, id, outcome)`). Today, `coding/extension/builtin/codemode/tool.go` simply blocks on it synchronously.
3. **Smart-batching push notification queue:** `vendor/github.com/MichaelKinsy/PiG/internal/subagents/manager.go` (`flushNotifications`, lines 1191–1316) already implements:
   - 40 ms idle debounce (`notificationTimer`),
   - sibling-group batching (`DefaultJoinMode` `"smart"`/`"group"` with 30 s window) so idle parents pay for **one** synthesis turn per batch instead of one per completion,
   - `<task-notification>` XML envelopes with bounded preview (`maxToolResultPreview`),
   - delivery into the agent loop via `Session.SendMessage(..., TriggerTurn: true, DeliverAs: DeliverAsSteer)` (`coding/session_subagents.go:56-58`),
   - session-branch persistence via `AppendCustomEntry("subagents:record", r)` and Agent Hub inspection (`hub.go`).
4. **Durable headless settlement:** `internal/workdesk/workdesk.go` settles on `submission.Wait(ctx)` + `root.WaitForIdle(ctx)`.

---

## 4. Concrete Design Recommendations for `tmih06/ompig-slim`

### 4.1 Introduce a Unified Session-Scoped `bgjobs.Manager` (Generalized from `subagents.Manager`)
- Create a single job registry (e.g., `vendor/.../PiG/internal/bgjobs` or session-owned service in `coding/`) that tracks all non-blocking work kinds: `bash`, `powershell`, `codemode`, `mcp` (long-running remote calls), and optionally bridges `subagents` notifications through the same coalescing queue.
- Reuse `subagents.Manager`'s proven delivery contract:
  - Push completions as `<task-notification>` (or `<background-result>`) custom messages via `Session.SendMessage(..., TriggerTurn: true, DeliverAs: DeliverAsSteer)` with deterministic `notification_id` for idempotency.
  - Keep the **40 ms idle debounce + sibling-group batching** (`DefaultJoinMode: "smart"`): when the parent is streaming, deliver immediately at the next tool boundary; when idle, coalesce completions from the same turn/group (up to a bounded wait) so parallel background `bash`/`codemode` jobs wake **one** parent turn.
  - Surface running/completed background jobs in the existing Agent Hub / `/tasks` view and footer status indicator (keeping dock height constant per `AGENTS.md`).

### 4.2 Tool Schema & Anti-Polling Design (Claude Code + OpenCode Pattern)
- **Add optional `background?: boolean` to `bash`, `powershell`, and `codemode`**, keeping existing `timeout` semantics:
  - Foreground call with `background` omitted/false: waits up to `timeout` (default 120 s). On expiry, **auto-backgrounds** (returning `job_id`, `status: "running"`, `full_output_path`, and a concise anti-polling instruction) **unless**:
    - the command starts with `sleep` (Claude Code heuristic to prevent poll-loops from spawning bg jobs),
    - `OMPIG_DISABLE_BACKGROUND_TASKS=1` or `--bare` is set, or
    - the call is nested inside a `codemode` script (see 4.3).
  - Explicit `background: true`: spawns immediately, returns `job_id` + `full_output_path`, and applies `timeout` as a hard kill deadline (e.g., default 30m–2h unattended cap, configurable).
- **Do NOT add a `TaskOutput` polling tool** (following Claude Code v2.1.277 and OpenCode's explicit anti-polling design). Models inspect partial output via `read` on `full_output_path`, and receive final head+tail output automatically via push notification.
- **Minimal control tools:** Add `task_stop(id)` (unified across bg shells, codemode scripts, and subagents) and `task_list()` (or expose via `/tasks` + Hub). Only add an explicit `task_wait(id, timeout)` if non-push callers or scripts need barrier synchronization.
- **Interactive keybind:** Bind `Ctrl+B` in `internal/codingagent/keybindings.go` to move the currently blocking tool call (`bash`, `codemode`, or foreground subagent) to background immediately without killing it.

### 4.3 Making Code Mode Backgroundable Without Half-Backgrounded Nested Calls
Adopt **OpenCode's `BlockingParent` architecture** on top of **PiG's existing `codemode.Sandbox.Start`**:
1. **Outer `codemode` tool owns the `bgjobs.Job`:**
   - Replace the synchronous wait in `coding/extension/builtin/codemode/tool.go` with `Sandbox.Start(jobCtx, code, opts)` registered in `bgjobs.Manager`.
   - Wait on `select { case <-runDone: ... case <-bgRequested: ... case <-fgTimer.C: ... }` (default 120 s foreground window, or immediate return when `background: true`).
   - On background transition, **detach the script's `jobCtx` from the tool-call timeout** (deriving it from the session root `ctx`, never `context.Background()`, per `AGENTS.md` learned rules) and return a receipt (`job_id`, `status: "running"`).
2. **Keep nested tool calls synchronous via `BlockingParent` context:**
   - Inject `bgjobs.WithBlockingParent(jobCtx, jobID)` into the context passed to `OnCall`.
   - When `bash`/`powershell` runs with a `BlockingParent` present, **disable auto-backgrounding on timeout** and raise its hard kill timeout (e.g., 10 min default, 2h max, matching OpenCode's `CODEMODE_TIMEOUT_MS`), throwing an error into JS on timeout. (Allow explicit `background: true` inside JS only if the script deliberately starts a daemon and consumes the returned `job_id`.)
3. **Output spill for backgrounded Code Mode:**
   - Bound the notification body with PiG's `OutputAccumulator` / `internal/outputfiles` and write large text or binary results to disk, passing `full_output_path` in the `<task-notification>` envelope.

### 4.4 Process Lifecycle, Caps, and Platform Cleanup
- **Reuse PiG's process-group / Job Object plumbing** (`bash_group_unix.go`, `bash_group_windows.go`), adding two hardening upgrades from Codex & OpenCode:
  1. **Graceful stop before kill on explicit cancellation:** Send `SIGTERM` to `-pgid` (Unix) → wait 3 s (`STOP_GRACE`) → `SIGSTOP` (macOS) + `SIGKILL` to `-pgid`. Keep `SIGKILL` on hard timeout/shutdown.
  2. **Linux `Pdeathsig: syscall.SIGTERM`** in `SysProcAttr` for non-daemonized children so a `SIGKILL`ed `ompig-slim` never orphans child processes.
- **Resource & concurrency caps:**
  - Cap active background jobs (e.g., `max_concurrent_bg_jobs = 16`, separate from subagents' `MaxConcurrent`) and retain at most `25` exited jobs in memory (pinning unconsumed jobs until their notification is delivered, per OpenCode's `retain` flag).
  - Add a hard spill-file byte limit in `OutputAccumulator` (e.g., 1–5 GB, matching Claude Code's 5 GB cap) that terminates runaway log-spewing jobs with an explicit stderr explanation.
  - Respect `AGENTS.md` goroutine rules: `wg.Add(1)` before every watcher goroutine, explicit `ctx` cancellation, and bounded drain on `Session.Close()`.

### 4.5 Persistence, Resume, and Headless (`workdesk`) Settlement
- **Phase 1 (Session-scoped + Durable Audit):** Persist job metadata via `AppendCustomEntry("bgjobs:record", rec)` (mirroring `subagents:record`), marking interrupted jobs as `cancelled` on restart so the model sees an accurate record rather than silently lost work.
- **Phase 2 (Optional Restart Survival):** Because `PiG/codemode` already implements deterministic replay (`StartedAt`, `Seed`, `Deliver`), `ompig-slim` can later replay interrupted Code Mode scripts by persisting their tool-call outcome log in `session.sqlite`—or run background shells under a lightweight local supervisor if cross-restart shell survival is needed in resident mode.
- **Headless / `workdesk` settlement (`internal/workdesk/workdesk.go`):**
  - Mirror Claude Code's `CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS` (default 10m idle ceiling; `0` = unlimited) and OpenCode's `SessionBackground.outstanding`:
    - Before `workdesk` marks a submission settled after `root.WaitForIdle(ctx)`, check for active **finite** background jobs (`codemode`, subagents, auto-backgrounded builds) and keep the loop open until they complete and their wakeup turn settles, or the idle ceiling expires.
    - Distinguish long-lived service processes (or terminate remaining background jobs cleanly on `SIGTERM` / budget cap / ceiling expiry) so a forgotten dev server never hangs a headless CI run indefinitely.
