# Harness improvement log (`feat/harness-bench` stack)

Chronological engineering log tracking every commit, hypothesis, ablation probe,
benchmark run, failure, regression, and score movement from the first commit on
`feat/harness-bench` (PR #148) through the stacked improvement PRs.

All live model evaluations use **free Devin models only** (`devin/swe-2-flash-max`),
measured in isolated Docker containers (`ompig-eval:py312`) on the 4-task frontier
suite (`version-resolver`, `cron-dst-schedule`, `crash-safe-kv`, `mica-interpreter`,
60 min timeout per trial). Priority order: **success rate**, then **tokens / tool
calls**, then **wall-clock time per task**.

---

## Phase 0 — Evaluation suite & baseline comparison (PR #148 base)

### Commits
- `8048118..fd1b6e5`: Built outcome evaluation runner (`scripts/harness_bench.py`),
  12 core + 14 hard tasks, hidden graders, zero-weight safety gates, Harbor /
  Terminal-Bench comparison adapter, and research notes (`docs/research/harness-bench-evals.md`,
  `docs/research/artificial-analysis-coding-evals.md`).
- `89e7c08`: Added 4 specification-driven `frontier` tasks (`version-resolver`,
  `cron-dst-schedule`, `crash-safe-kv`, `mica-interpreter`) and isolated container
  comparison against Devin CLI (`scripts/harness_container.py`).

### Baseline measurement (`main-frontier-ompig` vs `main-frontier-devin`, `n=3` trials/task, `12` valid trials each)

| Metric (`swe-2-flash-max`) | `ompig-slim` original (`bin/ompig-slim`) | Devin CLI |
|---|---:|---:|
| Mean score | **0.24** | **0.90** |
| Passes / full scores / zeros | `1 / 2 / 8` | `3 / 8 / 0` |
| `version-resolver` mean | `0.00` (`0.0, 0.0, 0.0`) | `0.83` (`1.0, 0.75, 0.75`) |
| `cron-dst-schedule` mean | `0.00` (`0.0, 0.0, 0.0`) | `1.00` (`1.0, 1.0, 1.0`) |
| `crash-safe-kv` mean | `0.83` (`1.0, 0.5, 1.0`) | `0.77` (`1.0, 0.8, 0.5`) |
| `mica-interpreter` mean | `0.12` (`0.0, 0.35, 0.0`) | `1.00` (`1.0, 1.0, 1.0`) |
| Terminal outcomes | `7 output_limit, 3 timeout, 2 completed` | `6 completed, 6 timeout` |
| Median seconds / turns | `1,617s / 3.5` | `3,556s / 52` |
| Total tool calls / tool errors | `172 / 9` | `733 / 45` |
| Median input / output / cache-read tokens | `14.6k / 131.2k / 3.5k` | `2.13M / 154.2k / 4.00M` |

**Infrastructure failures dropped from baseline:** 2 `cron-dst-schedule` trials died
with `disk I/O error (778)` (`model_error` / `process_error`) when `/tmp` (12 GB
RAM tmpfs) filled up; fixed operationally by setting `TMPDIR`/`GOTMPDIR` under
`~/.cache/ompig-147/`.

**Root diagnosis:** 7 of 12 `ompig-slim` trials died on turn 3 (`output_limit` at
131,072 output tokens) with the model repeating the same reasoning sentences
verbatim. Wire captures confirmed the model generated the repetition. Across all
12 Devin CLI trials, the longest stall without a new sentence was **≤ 4 KiB**
(even on 256–471 KiB thinking turns).

---

## Phase 1 — Initial Devin loop cut + retry steer (PR #148 commits `7be452d`, `d150838`, `bbc1097`)

### Changes
- `7be452d`: Added `devinThinking` (`128 KiB` no-new-sentence cutoff) reporting a
  retryable `thinking_loop` failure, plus cumulative-snapshot reduction.
- `d150838`: Added `internal/loopguard` `thinking-loop-redirect` hidden steer on
  `thinking_loop` errors so the retry is not identical to the failed request.
- `bbc1097`: Fixed `harness_container.py` to skip Devin's empty 1-token probes in
  turn and `length_stops` counts.

### Measurements & failures
- **`fixed-ompig` (`7be452d`, incomplete — killed under host memory pressure):**
  - `crash-safe-kv`: `0.75, 1.00, 0.00` (mean `0.58`, **down** from `0.83` baseline;
    trial 3 exhausted retries on loops and ended `model_error`).
  - `cron-dst-schedule`: `0.50, 0.20, 0.00` (mean `0.23`, **up** from `0.00`, all
    3 timed out; 2 trials reported `4,305s` and `4,679s` against `3,600s` cap).
  - `version-resolver` & `mica-interpreter`: incomplete (killed mid-run).
  - **Why it underperformed:** 27 of 140 replies were cut as loops, taking 56% of
    model time (4–12 min per 128 KiB cut). Without a steer, **14 of 22 retries
    (64%) re-looped immediately**.
- **`steer-ompig` (`bbc1097`, `n=1` trial on `crash-safe-kv`):**
  - Score `0.55` (`timeout`, `3,601s`), `52` turns, `1.06M` in / `73.8k` out /
    `4.78M` cache read (`5.91M` total tokens). Failed `transactions` and `repeated`.
  - **Why it underperformed:** 4 loop cuts burned ~20 of 60 minutes, discarding
    pre-loop analysis each time, and completed turns with partial repetition
    (`t03`: `251 KiB`, `t05`: `140 KiB`) inflated subsequent input context.

---

## Phase 2 — Primary-source harness research & fast `t3` ablation probes (`31881a4`)

### Research (`31881a4`, `docs/research/coding-agent-harnesses.md`)
Audited primary sources for Claude Code, Codex CLI (`openai/codex`), OpenCode v2
(`anomalyco/opencode`), DeepSeek Harness (`deepseek-ai/deepseek-harness`, identified
as `dsh`), Pi (`earendil-works/pi`), `oh-my-pi` (`can1357/oh-my-pi`), SWE-agent,
mini-swe-agent, Aider, Cline/Roo, Goose, Amp, Cursor, Cognition, Manus, and
empirical studies (JetBrains observation masking, Can Bölük hashline, LangChain
Terminal-Bench middleware, Factory compression).

### Fast `cron-dst-schedule` `t3` ablation probes (`~/.cache/ompig-147/probe_*.py`, `swe-2-flash-max`)

| Probe batch | Variant tested | Result | Takeaway |
|---|---|---|---|
| Batch 1 | `baseline`, `devin_sys`, `devin_sys_and_tools`, `no_config`, `no_topk_maxnl` | `no_topk_maxnl` → `invalid_argument`; `no_config` → 1024-token cap; `baseline`, `devin_sys`, and `devin_sys_and_tools` each looped **1/2 (50%)** | System prompt/tools alone did not eliminate loops; backend requires `topK`/`temperature > 0`. |
| Batch 2 | `temp_0.2`, `temp_0.6`, `temp_0`, `no_topk`, `cfg_only_maxtok`, `no_maxnl`, `no_planner`, `concise_nudge` | `temp_0`/`no_topk`/`cfg_only_maxtok` → `invalid_argument`; all 5 accepted variants (`temp_0.2`, `temp_0.6`, `no_maxnl`, `no_planner`, `concise_nudge`) **still looped (5/5)** | Sampling tweaks and short prompt nudges alone do not prevent `t3` loops. |
| Offline sweep | 216 recorded thinking blocks (`12` Devin CLI + `20+` `ompig-slim` trials) | `4–24 KiB` window at `85%` duplicate sentences + `2 KiB` exact suffix cycle: **`0` false positives** across all 12 Devin CLI trials (up to `471 KiB`) and healthy `ompig-slim` turns (`275 KiB`); **`40/40` (100%)** recall, cutting **4–7× faster** | Waiting `128 KiB` was unnecessary; loops can be cut within seconds of onset with zero false positives. |
| Batch 3 (`n=6`) | Wire parity (`userJwt` + `systemPromptCacheOptions` + `toolChoice: auto` + `disableParallel: false`) + `24 KiB` cut + progress-preserving continuation (`toolChoice: auto`) | `a1` still looped `6/6`; `a2` escaped `2/6` (`2.6–3.5s`), stopped with text `1/6`, **re-looped `3/6` (50%)** | Preserving pre-loop progress works when it escapes, but `toolChoice: auto` still lets `a2` re-loop 50% of the time. |
| Batch 4 | `toolChoice: "required"` vs `"any"` on continuation; `strip_prior_think`; `clean_tools` (no `codemode`/`goal`); `devin_exact_t3` | `"any"` → `invalid_argument`; **`toolChoice: "required"` escaped `2/2` with `0.0 KiB` thinking** (`write` in `73s`, `codemode` in `18s`); `strip_prior_think` looped `2/2`; `clean_tools` (`1/1`) & `devin_exact_t3` (`2/2`) succeeded (`RAW` thinking, `cacheR` up to `14k`) | **`toolChoice: "required"` on continuation eliminates continuation re-loops completely.** |
| Batch 5 (`n=6`) | Full `a1 (auto)` → `24 KiB` cut → `a2 (progress + toolChoice: "required")` (also verified without `userJwt`: `tool_call` in `33s`) | **`0/5` continuation re-loops (`0.0 KiB` thinking on every `a2`)**; **`5/6` (83%) emitted a real tool call** (`2× write`, `2× todo`, `1× read`), median total time **`151s`** (vs `840s+` `output_limit` death); `1/6` returned text with 0 tool calls (`stop`) | Must require `len(toolCalls) > 0` on continuation so prose-only replies fall back to `thinking_loop` retry + steer instead of ending the run early. |

---

## Phase 3 — Wave 1 implementation (`7e3ea95`, `416007f` on `feat/harness-bench`)

### Changes
- `7e3ea95`: Fast 3-shape thinking-loop detector (`2 KiB` exact suffix cycle, `4 KiB / 85%` repeated-sentence window, `16 KiB` fallback stall), pre-loop `progress()` preservation, one in-turn continuation with `toolChoice: "required"` (falling back to retryable `thinking_loop` + `loopguard` steer if no tool calls are emitted), plus Devin `systemPromptCacheOptions` (field 13), tail `promptCacheOptions` (field 8), and `toolChoice` (field 12).
- `416007f`: Updated `prompts/system.md` (incremental-turn pacing, pre-completion verification, allow lightweight checks when no test suite exists) and enabled `compat.supportsParallelToolCalls: True` in `scripts/harness_container.py`.

### Quality gate
- Full `make gate` passed (`0` `golangci-lint` issues, `go vet` ok, `semgrep-diff` ok, `diff-check` ok, ratchet ok, all Go `-race -shuffle=on` tests ok, manifest drift ok).
- `harness_bench.py --validate`: all 30 tasks validated (`reference=1.00, empty=0.00`), 26/26 `test_harness_bench.py` unit tests passed.

### Live container benchmark `v2-frontier-1x` (`ompig-v2` with `24 KiB` window before tightening to `4 KiB`, `trials=1, workers=2`)

| Task | Score | Terminal | Turns | Agent s | Tokens (in / out / cacheR / total) | Tool calls / err | Notes |
|---|---:|---|---:|---:|---|---:|---|
| `crash-safe-kv` | **1.00** | `completed` | 35 | `2,243s` | `963.5k / 85.8k / 1.81M / 2.86M` | `39 / 0` | **All 6/6 cases passed.** `0` retries, `0` loop errors. Beats `steer-ompig` (`0.55`, `5.91M`) and Devin CLI median (`0.77`, `2,431s`, `3.42M`). |
| `cron-dst-schedule` | `0.00` | `provider_quota_error` | 61 (56 active) | `3,346s` | `1.99M / 72.2k / 2.06M / 4.12M` | `58 / 4` | Escaped `t03` at `39 KiB` (vs 3/3 baseline deaths). Hit free-tier rate limit (`reset 15:14 UTC`) mid-fix on DST spring-forward. |
| `mica-interpreter` | `0.40` | `provider_quota_error` | 17 (12 active) | `1,079s` | `98.0k / 90.4k / 778.4k / 967k` | `14 / 0` | `t03` (`275 KiB` healthy reasoning) had **0 false cuts**; **99.8% cache hit** on `t05–t12`; passed 4/7 cases in 18 min before quota hit. |
| `version-resolver` | `0.00` | `provider_quota_error` | 5 (0 active) | `122s` | `0` | `0 / 0` | Hit `15:14 UTC` free-tier rate limit on `t01`. |

**Failure / bottleneck observed:** Running ~40 ablation probes immediately before the 4-task container run exhausted the Devin free-tier hourly quota mid-run. Tightened the loop window from `24 KiB → 4 KiB` (`0` false positives verified across all 12 Devin CLI trials + `mica-interpreter t03` + `crash-safe-kv t05`), rebuilt `ompig-v2`, and ran `v2-frontier-rest` right after `15:14 UTC`.

### Complete `ompig-v2` 4-task frontier run (`v2-frontier-1x` `crash-safe-kv` + `v2-frontier-rest` remaining 3 tasks, `n=1` smoke)

| Task | Score | Terminal | Turns | Wall s | Tokens (in / out / cacheR / total) | Tool calls / err | Auto-retries | Notes |
|---|---:|---|---:|---:|---|---:|---:|---|
| `crash-safe-kv` | **1.00** | `completed` | 35 | `2,243s` | `963.5k / 85.8k / 1.81M / 2.86M` | `39 / 0` | `0` | **6/6 cases passed.** Beats `steer-ompig` (`0.55`) and Devin CLI mean (`0.77`). |
| `cron-dst-schedule` | **1.00** | `completed` | 41 | `2,335s` | `1.09M / 178.1k / 5.01M / 6.28M` | `42 / 0` | `0` | **All cases passed** (vs `0.00` 3/3 baseline deaths). |
| `mica-interpreter` | **0.90** | `timeout` | 63 | `3,624s` | `1.87M / 193.6k / 4.73M / 6.79M` | `65 / 1` | `3` | **6/7 cases passed** (`core`, `scopes`, `errors`, `defer-try`, `limits`, `performance`; only `syntax` `0.10` failed). Recovered from 2 fast loop cuts (`371B` cycle + `4 KiB` `86%`) and 1 Devin `503`. |
| `version-resolver` | **0.00** | `timeout` | 18 | `3,608s` | `541.1k / 28.2k / 110.3k / 680k` | `19 / 1` | `1` | **New failure mode caught:** turn 18 ran `python3 /tmp/test_resolver.py` via `bash` without a `timeout`; solver hit an exponential path and hung inside `bash` for the remaining 36 minutes. |
| **4-task mean (`n=1`)** | **`0.725`** | `2 completed, 2 timeout` | `39` med | `2,972s` med | `4.46M in / 485.7k out / 11.66M cacheR` | `165 / 2` | `4` | **+0.485 over `0.24` baseline (3× score); 0 `output_limit` deaths.** |

---

## Phase 4 — Stacked PRs (Wave 2 improvements)

Synced `feat/harness-bench` (PR #148) with `origin/main` (`39fa4e2`) to resolve four merge conflicts (`Makefile`, `benchmarks/pi/package*.json`, `docs/benchmarks.md`) and enable full GitHub Actions CI. Stacked Wave-2 PRs sequentially on top of PR #148:

### Stack PR 1 — PR #167 (`feat/harness-loopguard-verify`, base: `feat/harness-bench`)
- **Goal:** Prevent premature stops with untested edits and break symptom-patching cycles on a single file (motivated by LangChain Terminal-Bench `PreCompletionChecklistMiddleware`, DeepSeek Harness stop-verification, and `cron-dst-schedule` / `crash-safe-kv` traces where the agent repeatedly edited one file without stepping back).
- **Changes (`fe21d99`, `internal/loopguard/` + `docs/loop-guard.md`):**
  - `verify.go`: `verifyTracker` tracks non-doc `edit`/`write` paths (skipping `.md`, `.markdown`, `.txt`, `.rst`, `.adoc`) since the last successful `bash`/`powershell` command (including nested `codemode` actions). On `OnAgentBeforeSettle`, if unverified edits remain, injects one hidden `unverified-edits-reminder` with `Continue: true` (once per edited batch, capped at `2` per run; skipped when already continuing or when the assistant ended by asking the user a question `?`).
  - `thrash.go`: `editThrash` counts successful `edit`/`write` turns per hashed file path across a run (including interleaved shell runs and nested `codemode` edits). At `6` turns on the same file, appends one hidden `edit-thrash-redirect` advisory steer and resets that file's counter.
  - `guard.go` + `guard_test.go` + `verify_thrash_test.go`: wired both trackers into `loopguard.Extension` with reset on `OnAgentStart`, added unit tests and real-`coding.Session` integration tests (`go test -race ./internal/loopguard`, `golangci-lint`, `semgrep`).
- **CI catch & fix (`9c38b55`):**
  - **Failure observed:** GitHub Actions `Native smoke-0` and `Native smoke-1` failed on `scripts/smoke-test-streaming-rules.py` (both headless and `--tui`) because 1–2 turn file-write fixtures with no shell history received an extra verification-nudge turn (`4` requests vs expected `3`).
  - **Root fix:** Tightened `verifyTracker` to activate only when the run already ran `bash`/`powershell` (`sawShell`) or reached multi-step coding work (`toolTurns >= 3`), so quick 1–2 turn file writes settle cleanly while multi-step tasks and post-test edits still get nudged. Verified all `smoke-test-streaming-rules.py` headless, fullscreen, and regular cases pass locally, pushed `9c38b55`, and synced forward into PR #168 (`ddc727f`) and PR #169 (`cbbea87`).

### Stack PR 2 — PR #168 (`feat/harness-bash-headtail`, base: `feat/harness-loopguard-verify`)
- **Goal:** Preserve BOTH the opening failure/traceback header AND the final summary when `bash`/`powershell` output exceeds `2000` lines or `50 KB` (Codex CLI & Claude Code head+tail pattern; previously tail-only truncation dropped the first error in long pytest/compiler outputs).
- **Changes (`6ac667b`, `vendor/github.com/MichaelKinsy/PiG/internal/codingagent/tools/`):**
  - `output_accumulator.go`: keep a bounded UTF-8-safe `head` prefix (`maxBytes/2 + 2` bytes) alongside the rolling `tail`. When output is truncated and both halves fit whole lines with middle lines omitted, `Snapshot` emits a 50/50 head+tail split around `[... N lines omitted ...]` while still spilling the complete raw stream to the temp file; single gigantic lines fall back cleanly to `LastLinePartial` tail truncation.
  - `shell_tool.go`: update `formatShellOutput` notice to `[Showing first H and last T of N lines ...]` when head+tail split is active, and update the shell tool description.
  - `output_accumulator_headtail_test.go`: unit + `BashTool.Execute` tests covering line-limit split, byte-limit split across multi-byte UTF-8 chunks, single-line fallback, and full temp-file integrity.

### Stack PR 3 — PR #169 (`feat/harness-context-pruning`, base: `feat/harness-bash-headtail`)
- **Goal:** Trim oversized stale tool outputs before expensive full LLM compaction triggers — without breaking prompt-cache hit rates — and guide the model to actually use `codemode` for batched multi-step inspections (only 1/468 calls in baseline traces).
- **Changes (`8a8c41c`):**
  - `internal/contextprune/prune.go` + `prune_test.go`: hidden `OnContext` inline extension (`context-prune`, wired in `cmd/ompig-slim/main.go`). Watermark-gated (`>= 55%` of context window, min `40k` tokens) and sticky: replaces oldest `>= 2 KB` text-only tool results outside the protected recent tail (`20k` tokens and `6` tool results) with stable byte-for-byte placeholders down to `40%`, then keeps the exact same prefix across subsequent turns until the next watermark or compaction. Never mutates persisted transcripts or image results.
  - `prompts/system.md`: added concise guidance under `<tools>` to batch multi-file reads, searches, or chained verification checks in a single `codemode` script returning distilled output.
  - `docs/compaction.md`: documented stale tool-result pruning policy.

### Stack PR 4 — PR #170 (`feat/harness-bash-timeout`, base: `feat/harness-context-pruning`)
- **Live incident that triggered this PR:** While initially evaluating slow shell handling, live inspection of `v2-frontier-rest` caught `version-resolver` hanging at `16:20:26 UTC` on turn 18 inside `bash({"command": "cd /work && python3 /tmp/test_resolver.py 2>&1 | tail -40"})` **with no `timeout` argument**. Its buggy backtracking solver entered an exponential path, and because `bash` had no default timeout, it blocked the entire remaining trial wall clock (explaining why Devin CLI called `kill_shell` 8× across 12 trials!).
- **Design decision:** Instead of adding a heavy cross-platform background-process daemon (`get_output` / `kill_shell`, which cost Devin CLI 71 extra polling calls and adds Windows orphan-process cleanup risk), add a **120-second default safety timeout** to `bash` / `powershell` when `timeout` is omitted — matching Claude Code, OpenCode v2, and DeepSeek Harness — while allowing callers to pass any explicit larger `timeout` and returning partial output plus a clear recovery hint when a command times out.
- **Changes (`55a07c5`, `vendor/github.com/MichaelKinsy/PiG/internal/codingagent/tools/`):**
  - `shell_tool.go`: set `defaultShellTimeoutSeconds = 120.0` when `p.Timeout == nil`, update schema description, and append an actionable recovery hint (`process group killed`, fix infinite loop or re-run with a larger `timeout`).
  - `shell_timeout_test.go`: unit tests verifying default 120s timeout, explicit override (`600`), and partial-output + recovery-hint timeout formatting.

### Stack CI verification (all 5 PRs)
- **PR #148 (`feat/harness-bench`):** `28/28` checks green (initial `Go check (ubuntu-latest)` hit a single `main` flake in `TestUsageRouteLearnsProviderAccessForUnlistedModel`; rerun passed).
- **PR #167 (`feat/harness-loopguard-verify`):** `22/22` checks green (after fixing `smoke-test-streaming-rules.py` in `9c38b55`).
- **PR #168 (`feat/harness-bash-headtail`):** `22/22` checks green (initial Windows run hit the existing `TestKillDuringUnsafeTool` TempDir flake; passed cleanly after sync `ddc727f`).
- **PR #169 (`feat/harness-context-pruning`):** `22/22` checks green.
- **PR #170 (`feat/harness-bash-timeout`):** `22/22` checks green.

---

## Phase 5 — Full stacked `ompig-v3` evaluation (`v3-vr-smoke` + `v3-frontier-rest`, `n=1` smoke)

Built static container binary `~/.cache/ompig-147/ompig-v3` from `feat/harness-bash-timeout` (`55a07c5`, containing Wave 1 + Stack PRs #167–#170) and ran all 4 frontier tasks (`devin/swe-2-flash-max`, `--workers 1`, isolated Docker `ompig-eval:py312`).

| Task | Score | Terminal | Turns | Wall s | Tokens (in / out / cacheR / total) | Tool calls / err | Auto-retries | Wave-2 triggers | Notes |
|---|---:|---|---:|---:|---|---:|---:|---|---|
| `crash-safe-kv` | **0.55** | `completed` | 64 | `2,703s` | `1.61M / 25.5k / 4.16M / 5.80M` | `65 / 6` | `2` | `codemode: 3`, `edit_thrash: 1` | Passed `basics`, `crash`, `space`, `performance`; missed `transactions` (`unexpected Conflict`) & `repeated` (`seed 10 round 3`). Same high-variance split seen on baseline (`1.0, 0.5, 1.0`) & Devin CLI (`1.0, 0.8, 0.5`). Output tokens **3.4× lower** than `v2` (`25.5k` vs `85.8k`). |
| `cron-dst-schedule` | **1.00** | `timeout` | 80 | `3,606s` | `1.64M / 54.0k / 8.32M / 10.01M` | `82 / 10` | `1` | **`bash_timeout: 4`**, `codemode: 1`, `edit_thrash: 2` | **All cases passed (`1.00`) — directly rescued 4× by Stack PR 4 (#170)** when its solver hung in `bash`. Output tokens **3.3× lower** than `v2` (`54.0k` vs `178.1k`). |
| `mica-interpreter` | **0.90** | `timeout` | 155 | `3,623s` | `2.08M / 159.3k / 13.64M / 15.88M` | `295 / 138` | `1` | `codemode: 2` (~140 negative tests in 1 turn!), `edit_thrash: 5`, `compactions: 1` | **6/7 cases passed** (same `syntax` `0.10` miss as `v2`; `core`, `scopes`, `errors`, `defer-try`, `limits`, `performance` all passed). Used all major tools (`bash`, `read`, `write`, `edit`, `grep`, `todo`, `codemode`, `goal`). |
| `version-resolver` | **0.00** | `timeout` | 123 | `3,608s` | `2.72M / 87.9k / 9.31M / 12.11M` | `125 / 23` | `2` | `codemode: 2`, `edit_thrash: 3` | **0 hangs** (vs `v2` stuck 36 min on turn 18); **99.9% cache hit** (`163k` cacheR vs `77` uncached on `t122`). Own spec tests passed by turn 99, then spent 25 min stress-testing random graphs (`scale`), did a full rewrite at turn 119 (min 57) that broke `satisfies('0.0.1', '=0.0.2')`, and timed out before fixing it. |
| **4-task mean (`n=1`)** | **`0.6125`** | `1 completed, 3 timeout` | `101.5` med | `3,607s` med | `8.05M in / 326.6k out / 35.43M cacheR` | `567 / 177` | `6` | `4× bash_timeout`, `8× codemode`, `11× edit_thrash` | **+0.37 over `0.24` baseline (2.6×); `-0.11` vs `v2` `n=1` smoke purely from `crash-safe-kv` variance (`0.55` vs `1.00`).** |

---

## Cross-arm chronological progression summary (`devin/swe-2-flash-max`, 4-task frontier suite)

| Arm | Trials/task | `crash-safe-kv` | `cron-dst-schedule` | `mica-interpreter` | `version-resolver` | **4-task mean** | `output_limit` deaths | Key takeaway |
|---|---:|---:|---:|---:|---:|---:|---:|---|
| `main-frontier-ompig` (baseline) | `n=3` | `0.83` | `0.00` | `0.12` | `0.00` | **`0.24`** | **7 / 12** | Turn-3 thinking loops killed 58% of trials. |
| `fixed-ompig` (`128 KiB` cut only) | partial | `0.58` | `0.23` | *killed* | *killed* | *incomplete* | `0` | **Regressed `crash-safe-kv` (`0.83 → 0.58`)**: 64% of retries re-looped; slow cuts burned 56% of wall clock. |
| `steer-ompig` (`128 KiB` + steer) | `n=1` | `0.55` | — | — | — | *partial* | `0` | Still burned ~20/60 min on 128 KiB cuts and discarded pre-loop analysis. |
| **`ompig-v2` (Wave 1: PR #148)** | `n=1` smoke | **1.00** | **1.00** | **0.90** | `0.00` | **`0.725`** | **0 / 4** | **3× baseline!** Fast `4 KiB` loop cut + `toolChoice: "required"` continuation + prompt caching eliminated loop deaths; caught unbounded `bash` hang on `version-resolver`. |
| **`ompig-v3` (Wave 1 + PRs #167–#170)** | `n=1` smoke | `0.55` | **1.00** | **0.90** | `0.00` | **`0.6125`** | **0 / 4** | **2.6× baseline.** PR #170 rescued `cron-dst-schedule` `4×` (`1.00`) and stopped `version-resolver` hanging (`123` active turns); `codemode` jumped `50×` (`0.04 → 2.0/trial`); output tokens dropped `1.2–3.4×`; lower `n=1` mean vs `v2` is `crash-safe-kv` variance (`0.55` vs `1.00`). |
| `main-frontier-devin` (Devin CLI) | `n=3` | `0.77` | `1.00` | `1.00` | `0.83` | **`0.90`** | `0 / 12` | Reference bar; still has `0.50` variance on `crash-safe-kv` and `0.75` timeouts on `version-resolver`. |

### Honest lessons & candidates for next iteration
1. **Stack PR 5 (`feat/harness-thrash-precision`, base: `feat/harness-bash-timeout`):**
   - **Trace-driven finding from `ompig-v3`:** Inspecting all 11 `edit-thrash-redirect` firings across `ompig-v3` showed false positives during healthy incremental development: `mica-interpreter` fired at **turn 8** while simply writing `mica.py` in chunks (0 failing tests), `cron-dst-schedule` fired on `/work/selfcheck.py` (`t024`) and again on `/work/cron.py` (`t073`, right when it already passed `1.00`, causing 6 extra verification turns that pushed it past the 60-min timeout), and `version-resolver` fired on its own test file (`t036`) and at `t119` right as it did a risky full rewrite.
   - **Fix (`internal/loopguard/thrash.go`):** Gate `edit-thrash-redirect` on **failing shell feedback** (`>= 2` failing `bash`/`powershell` runs since the last passing shell check) and reset per-file edit counts on every passing shell check. Softened wording to focus on root-cause fixes rather than nudging full rewrites.
2. **Controlled `n=3` confirmation benchmark (`ompig-v4`):** Run all 4 frontier tasks at `--trials 3 --workers 1` (`12` trials total) to measure steady-state mean score with reduced variance and clean CPU isolation.
3. **Model/spec nuance (`mica-interpreter` `syntax` `0.10`):** Both `v2` and `v3` missed the exact same `syntax` test case (lexer reported unterminated string on line 3 before parser reported stray `}` on line 2) — pure model spec nuance, not a harness issue.

---

## Phase 6 — Wave 3 trace-driven stack (PRs #172–#174, built while `v4-frontier-3x` runs)

Forensic audit of the first 8 completed `v4-frontier-3x` trials (`1,154` turns) against Devin CLI (`main-frontier-devin`) revealed why `ompig-v4` used 2–3× more turns (`92–255` vs `33–80`) and triggered `5` full LLM compactions (vs Devin CLI's `0`): `85` solo `todo`-only turns + `17+` `todo` schema errors, `20+` unmatched `edit` failures forcing extra `read` turns, `123` repeat-file `read`s, and `94.8%` single-call turns.

- **Stack PR 6 — PR #172 (`feat/harness-todo-ergonomics`, base: `feat/harness-thrash-precision`):** Accept singular `task` on `todo` `init`/`append`, strip rendered `[in_progress]`/`[pending]` status tags on fallback lookup, and update `prompts/system.md` to pair `todo` updates with real work, batch multi-hunk edits into `edits[]`, and keep files runnable after every step.
- **Stack PR 7 — PR #173 (`feat/harness-edit-recovery`, base: `feat/harness-todo-ergonomics`):** Add strictly unique uniform-indentation-shifted fallback matching in `edit_indent.go` and append a bounded 7-line source excerpt around the top candidate on unmatched `edit` errors so the model can retry without an extra `read` turn.
- **Stack PR 8 — `feat/harness-prune-superseded` (base: `feat/harness-edit-recovery`):** Prioritize pruning superseded `read` tool results (files later edited, written, or re-read) before unique tool outputs when a cache watermark triggers in `internal/contextprune`.

---

## Phase 7 — Explicit background tool execution research and implementation

- **User requirement:** allow long-running `bash` work to run in the background without blocking concurrent agent work, research Claude Code, OpenAI Codex CLI, and OpenCode, and extend the same capability to `codemode` and other long-blocking tool work where practical.
- **Research:** `docs/research/background-execution-harnesses.md` compares primary-source Claude Code, Codex CLI `84177a70`, and OpenCode `51ad7bc5` implementations. The portable common denominator adopted here is explicit backgrounding plus push-based completion notification, bounded previews, task inspection/cancellation, and session-owned cleanup. Codex-style persistent PTY polling and OpenCode-style durable process resurrection are deliberately not part of this first implementation.
- **Implementation:**
  - Added a session-scoped `internal/backgroundtasks` manager in vendored PiG. It starts tool execution on an owned goroutine with a detached but value-preserving context, tracks running/terminal state and latest partial output, batches terminal results, and injects them as `background:notification` steering messages with `TriggerTurn` using the same delivery pattern as subagents.
  - Added `run_in_background` to `bash`, `powershell`, and `codemode` schemas and intercept those calls in `sessionBoundTool.Execute` after session environment and tool context binding. The original tool implementation and process/worker lifecycle remain unchanged.
  - Added the `background_task` control tool with `list`, `output`, and `cancel` actions. Output is push-first; exact output retrieval consumes a terminal result so it is not notified twice.
  - Print mode waits for background task quiescence and their result turns with a default ten-minute ceiling configurable through `OMPIG_PRINT_BG_WAIT_CEILING_MS` (`0` means unlimited).
  - Session close/replacement cancels background tasks and joins their cleanup after aborting foreground work, preserving process-group and codemode-worker cancellation ownership.
- **Boundary:** Background tasks are memory-only and session-scoped; they are not durable across process restart. Foreground shell timeout behavior is unchanged rather than auto-promoting to background.
