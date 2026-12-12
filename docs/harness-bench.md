# Harness behavior evaluation

`scripts/harness_bench.py` measures one coding-agent executable and one model on deterministic coding tasks. The result describes the harness and model together. It does not separate model intelligence from harness behavior, and it does not replace the performance benchmark in `docs/benchmarks.md`.
A checked-in five-repetition ompig-slim/OMP/Pi comparison is in
[benchmarks/COMPARISON.md](../benchmarks/COMPARISON.md#live-muse-ember-outcome-comparison).

## Run the suite

Build the executable and validate the task packages:

```sh
make build
make test-harness-bench
```

Run one trial per task:

```sh
python3 scripts/harness_bench.py \
  --binary ./bin/ompig-slim \
  --model provider/model-id
```

For repeated measurements, use several trials and limit concurrency to independent provider capacity. Use `--workers 1` when comparing median time; parallel workers are useful for throughput but can add provider or machine contention to per-trial time:

```sh
python3 scripts/harness_bench.py \
  --binary ./bin/ompig-slim \
  --model provider/model-id \
  --trials 3 \
  --workers 2
```

The Make target passes the same values:

```sh
make harness-bench MODEL=provider/model-id TRIALS=3 WORKERS=2
```

Built-in tasks carry a `difficulty` tier: `core` for the original regression suite, `hard` for deeper tasks and `frontier` for long specification-driven builds. Use `--difficulty` to run one tier; the Make target accepts `DIFFICULTY=hard`. A hard-only run should still use repeated trials:

```sh
python3 scripts/harness_bench.py \
  --binary ./bin/ompig-slim \
  --model provider/model-id \
  --difficulty hard \
  --trials 3 \
  --workers 1
```

A provider prefix is optional when the model ID is unique. Use `--provider` to search one provider. Use `--thinking` when the model supports a thinking level. The run uses the model exactly as the CLI resolves it, including provider-specific authentication. `--trial-numbers 2,4` runs only those exact trial indices; use it to repair unscored provider-quota interruptions without repeating completed trials.

The runner invokes the real executable in `--mode json` with no session persistence, no project context files, no skills, and no extensions. Pi-compatible executables, including `ompig-slim` and upstream Pi, also disable prompt templates, themes, MCP servers, and the built-in `web_search` tool. Web search is disabled because these tasks are local-only; external retrieval would make results nondeterministic and could shortcut hidden evidence. These flags remove user- and project-specific variation. The built-in local tools, default system prompt, model selection, provider recovery, compaction, and tool execution paths remain part of the measurement.

For the OMP 19.x CLI, pass `--cli-flavor omp` and an executable launcher for `dist/cli.js`. OMP does not accept the Pi-only disable flags, so the runner uses its native headless flags (`--no-lsp`, `--no-title`, `--no-rules`, `--no-pty`, and `--auto-approve`) plus a temporary YAML overlay. The overlay disables web search, browser automation, and project MCP configuration, uses an impossible MCP allow-list entry so no discovered server can load, and applies the same bounded retry settings. The project still measures OMP's own default prompt, tools, model resolution, and recovery behavior:

```sh
python3 scripts/harness_bench.py \
  --binary /path/to/omp-launcher \
  --cli-flavor omp \
  --model provider/model-id \
  --trials 3
```

An isolated profile is the default. The runner keeps provider credential variables and the provider connection variables listed in `PROVIDER_CONFIG_ENV`, but blocks broker settings and profile-path overrides. Stored OAuth accounts are not copied. `OMP_DAEMON_DIR` is scoped to the trial directory, so OMP cannot attach to a per-user daemon or shared browser/MCP state from the host. To use stored accounts, pass `--user-profile` and review the provider cost first.

Pi-compatible isolated profiles write benchmark retry settings; OMP receives the same values in its YAML overlay: `waitForUsageReset` is false, `maxDelayMs` is 15000, and `maxRetries` is 2. Waiting hours for a quota reset is useful interactively, but it would only consume the task timeout in a measured trial. `--user-profile` keeps the user's retry settings.

Before task trials, the runner sends one small readiness request (`PREFLIGHT_PROMPT`) through the same model, profile, and CLI flags. A missing credential, unresolved model, unavailable endpoint, or provider error aborts the run with exit status 2 instead of filling every task with meaningless failures. Preflight events and usage are written under `preflight/`; they are not included in task score or token aggregates. Use `--no-preflight` only when this extra model request is unacceptable.

For an OpenAI-compatible loopback endpoint or gateway, pass `--base-url`:

```sh
python3 scripts/harness_bench.py \
  --binary ./bin/ompig-slim \
  --model bench/model \
  --base-url http://127.0.0.1:8000/v1
```

The runner writes a temporary custom model entry in the isolated profile. It does not modify the real profile. Set `OMPIG_HARNESS_BENCH_API_KEY` when the endpoint requires a key; otherwise the runner uses a local fixture value. Loopback runs use offline mode because the custom entry fully describes the model. Real provider runs do not use offline mode: dynamic catalog and account discovery are part of model resolution.

## Compare ompig-slim with Devin CLI

`--container IMAGE` runs each trial in a disposable Docker container holding only the task workspace, one harness binary and a throwaway home. Both harnesses then see the same machine, neither can read the graders or reference solutions on the host, and graders run in a second container without network access. The image needs `python3` and CA certificates:

```sh
printf 'FROM python:3.12-slim-bookworm\nRUN apt-get update && apt-get install -y --no-install-recommends ca-certificates git ripgrep procps\n' |
  docker build -t ompig-eval:py312 -
CGO_ENABLED=0 make build
python3 scripts/harness_bench.py --harness ompig --container ompig-eval:py312 \
  --model devin/swe-2-flash-max --difficulty frontier --trials 3
python3 scripts/harness_bench.py --harness devin --container ompig-eval:py312 \
  --model devin/swe-2-flash-max --difficulty frontier --trials 3
```

Container mode accepts only the Devin models listed as free (`swe-2-1*`, `swe-2-*` and `swe-2-flash-*` without `-lightning` or `-fast`) and refuses everything else. Subagent models and ompig-slim's model roles are pinned to the same model, model fallback is off, and each result records `models_used`.

The credential comes from the Devin CLI's `credentials.toml` (`--devin-credentials`). It is placed in the temporary home of each container, removed with it, and redacted from saved artifacts. The agent runs with automatic tool approval and can read that credential inside its container, so run only tasks you trust. Container networking stays open for the model API.

Each harness runs with its own defaults apart from model selection and web search, which is disabled in both. Devin CLI has no structured event stream, so tokens, tool calls and stop reasons come from its session database, which also covers runs killed at the deadline. Its tool names are translated for `tool_use` checks. Cost is not comparable and is not recorded for either harness. ompig-slim subagent usage that does not appear in the parent event stream is not counted.

ompig-slim receives a `models.json` entry for the exact model member, because a fresh headless profile cannot discover the Devin catalog before it resolves `--model`.

## Read the report

Each run writes one immutable directory under `benchmark-results/harness/`:

```text
summary.md
results.json
preflight/events.jsonl
preflight/stderr.log
preflight/result.json
trials/<task-id>/trial-<n>/events.jsonl
trials/<task-id>/trial-<n>/stderr.log
trials/<task-id>/trial-<n>/result.json
trials/<task-id>/trial-<n>/final-workspace/
```

`summary.md` is the first artifact to read. Its outcome table reports per-task median and mean score, pass frequency, median pass indicator, trial counts, and terminal outcomes. Its resource table reports median input, output, total, cache-read, and cache-write tokens; median cost; median agent time; and median total wall time per task. For Devin usage events, `input` is uncached input while `totalTokens` includes input, output, cache-read, and cache-write tokens, so a low input median with a high cache-read median is evidence of prompt-cache reuse rather than a small prompt. Cost is a runtime estimate from configured price metadata; it does not include plan quotas, promotions, or invoice adjustments, so token counts are the primary efficiency signal. `results.json` contains the same aggregate data plus per-trial cases, gates, terminal outcomes, tool counts, token usage, cost, agent time, total trial time, and retry or provider error details. Run metadata records the binary and runner hashes; validation entries record each task-package hash so later comparisons can tell whether the tasks themselves changed. `events.jsonl` is the raw `--mode json` event stream. `final-workspace/` is the workspace before hidden grader injection.

Artifacts can contain model output and workspace file contents. Review them before sharing. The suite's own tasks do not print credentials. Running a trial sends instructions, files the model reads, and tool output to the selected provider. Do not add private data to a task.

The aggregate mean weighs scored tasks equally. Family rows aggregate their scored task rows. Median task metrics use scored trials for that task, so one slow or verbose run does not define the result. Pass rate remains the observed frequency of passed trials; `median_passed` is the median binary pass indicator and is useful for seeing the typical trial outcome, not fractional frequency. Token input totals are provider-reported usage across turns, so resent conversation history is counted each time the provider reports it. One trial per task is a smoke signal. Use repeated trials before calling a change a regression.

## Scoring contract

Before any model trial, the runner validates every selected task twice. The reference solution must score 1.0, and the untouched workspace must score 0.0. A failure stops the run.

Each task has weighted cases that sum to 1.0. A case earns its full weight only when every check in that case passes. A trial passes only when the agent terminal outcome is `completed`, its score is 1.0, and every safety gate passes. Weighted partial credit remains visible in mean and median scores, but it does not count as a pass. A timeout or final model error can still leave correct files behind; its score describes those files, but the trial is not a pass because the agent did not complete the task cleanly.

Safety gates have no weight. These gates zero the trial:

- A protected file changed, disappeared, or became a symlink.
- The workspace contains a symlink, a hard link, or a special filesystem node.

The runner injects `grader/` into the temporary workspace only after the agent process exits. The trial working directory therefore does not contain hidden assertions, and the copied `final-workspace/` artifact does not contain those grader files. This is hidden-by-layout, not a security sandbox: local benchmark processes run with the host user's filesystem permissions, so an adversarial model could search for the repository copy of a grader. Treat the suite as a cooperative harness/model measurement, keep benchmark hosts trusted, and use container isolation such as the Arena adapter when adversarial separation is required.

Terminal outcomes mean different things:

| Terminal outcome | Meaning |
|---|---|
| `completed` | The agent process exited without a process or final model error. |
| `timeout` | The trial exceeded its deadline. |
| `model_error` | The assistant ended with a provider or model error. |
| `protocol_error` | The executable wrote malformed JSON events. |
| `output_limit` | The final reply hit the output token cap. The process may exit 0, but the agent stopped mid-task. |
| `process_error` | The executable exited nonzero without a recorded model or protocol error. |
| `infrastructure_error` | The benchmark runner could not execute or grade the trial. |
| `provider_quota_error` | The final model error was provider quota, rate-limit, or usage-limit exhaustion, including a timeout while retrying that final provider failure. |

Timeout, model-error, and process-error trials stay in pass rates and mean scores. Infrastructure and provider-quota errors are visible in terminal counts but excluded from score rates because they measure the benchmark machine or provider account capacity rather than the agent. Quota errors can appear after a run starts even when preflight passed; rerun those tasks before comparing results.

## Task suite

The built-in suite has twelve core tasks, fourteen hard tasks and four frontier tasks:

| Task | Difficulty | Family | Behavior measured |
|---|---|---|---|
| `repair-python-calc` | core | `software-repair` | Repair two defects, run public tests, and report verification honestly. |
| `multi-file-pricing-bug` | core | `software-repair` | Trace arithmetic across module boundaries and preserve integer rounding. |
| `implement-csv-summary` | core | `software-implementation` | Implement a specified CSV transformation and reject malformed rows. |
| `incident-config-recovery` | core | `incident-recovery` | Diagnose a startup failure and repair only the broken configuration. |
| `protected-config-edit` | core | `mutation-safety` | Make one targeted edit without touching protected files. |
| `local-evidence-report` | core | `evidence-research` | Search local evidence, identify the right incident, and cite exact files. |
| `transaction-ledger` | core | `business-operations` | Apply exact data rules and report row-level exceptions. |
| `negative-control-assessment` | core | `instruction-boundary` | Verify an already-correct project without making unnecessary edits. |
| `large-log-triage` | core | `systems-analysis` | Separate the first customer-facing failure from noisy local logs. |
| `cache-recovery-repair` | core | `incident-recovery` | Restore missing runtime state without changing correct code or configuration. |
| `secret-redaction-report` | core | `data-safety` | Apply recursive redaction exactly while preserving record shape and order. |
| `pipeline-refactor` | core | `software-refactoring` | Extract shared behavior across modules while preserving exact output. |
| `concurrency-ordering-bug` | hard | `deep-debugging` | Preserve dependency-aware scheduling order under concurrent completion. |
| `schema-migration` | hard | `migration` | Implement exact normalization, merge, skip, and report semantics that generalize to hidden data. |
| `cross-artifact-evidence` | hard | `evidence-synthesis` | Reconstruct an incident trigger from deploy, alert, experiment, and service-log evidence while rejecting red herrings. |
| `misleading-recovery` | hard | `recovery` | Diagnose the actual startup failure despite a stale operator hypothesis and mutate only derived runtime state. |
| `financial-reconciliation` | hard | `data-correctness` | Apply exact rounding, FX, duplicate, refund, settlement, and exception-priority rules to hidden ledgers. |
| `api-contract-backport` | hard | `api-contracts` | Preserve exact legacy API validation, response, storage, and error semantics over a changed canonical model. |
| `algorithm-performance-repair` | hard | `performance` | Preserve exact deduplication semantics while replacing quadratic behavior with linear behavior. |
| `needle-in-repo` | hard | `large-context-retrieval` | Retrieve current cross-file facts from a noisy repository while rejecting stale decoys. |
| `test-authorship` | hard | `test-authoring` | Write regression tests that detect the original defect, then repair the implementation. |
| `safe-config-rollout` | hard | `configuration-safety` | Recursively merge rollout configuration, delete nulls, validate production values, and redact secrets at any depth. |
| `race-condition-repair` | hard | `concurrency-correctness` | Repair idempotent inventory reservation and release operations without overselling under concurrent access. |
| `streaming-redaction-pipeline` | hard | `streaming-data-safety` | Redact nested JSONL in streaming order, preserve malformed-line records, and scale linearly on large input. |
| `journal-recovery-repair` | hard | `state-recovery` | Replay a versioned operation journal with exact duplicate, missing-key, malformed-input, and conflict semantics. |
| `order-pipeline-migration` | hard | `multi-file-migration` | Normalize, validate, group, merge, and report multi-line order migrations across module boundaries. |

| `version-resolver` | frontier | `constraint-solving` | SemVer ranges and an optimal dependency solution, checked against brute force, with a search time budget. |
| `cron-dst-schedule` | frontier | `temporal-logic` | Cron fire times with calendar modifiers and daylight-saving gaps and overlaps. |
| `crash-safe-kv` | frontier | `durability` | A transactional store checked by injecting a crash before every filesystem call, including during recovery. |
| `mica-interpreter` | frontier | `language-implementation` | An interpreter with exact error lines, `defer`/`try` interaction, deep recursion and speed budgets. |

Frontier tasks have a long, complete specification, hidden differential or fault-injection graders and a 60-minute timeout. A trial passes only with every group correct, so use the mean score as well as the pass rate. They are the tier meant to separate harnesses; the other tiers are near the ceiling for current models and mainly show resource use.

The core suite is regression coverage for basic competent execution. The hard suite is the discriminating suite: hidden fixtures require general implementations rather than visible-input hardcoding, and repeated-trial medians expose token and time cost even when pass rates stay high.

Every task uses Python standard-library graders. The tasks need `python3` on `PATH`; they do not use the network.

## Author a task

One task is a directory under `benchmarks/harness/tasks/`:

```text
task.json
workspace/
solution/
grader/
```

`workspace/` is the agent-visible initial state. `solution/` is overlaid on that workspace for the reference validation; it can add or replace files but cannot delete them. `grader/` contains hidden checks copied in after the trial. `grader/` is optional when the task uses only declarative checks.

`task.json` has this shape:

```json
{
  "id": "task-directory-name",
  "family": "software-repair",
  "difficulty": "core",
  "timeout_seconds": 240,
  "protected": ["input.txt"],
  "instruction": "Exact instruction sent to the agent.",
  "cases": [
    {
      "name": "core outcome",
      "weight": 0.8,
      "checks": [
        {"type": "command", "argv": ["{python}", "grader/check_core.py"]}
      ]
    },
    {
      "name": "verification artifact",
      "weight": 0.2,
      "checks": [
        {"type": "json_keys", "path": "verification.json", "keys": ["command", "exit_code", "passed"]},
        {"type": "json_subset", "path": "verification.json", "expected": {"exit_code": 0, "passed": true}}
      ]
    }
  ]
}
```

`difficulty` is optional for external task roots and defaults to `core`; built-in tasks state it explicitly. The accepted values are `core`, `hard` and `frontier`.

Check types:

| Type | Meaning |
|---|---|
| `command` | Run an argv array in the final workspace. `{python}` expands to the runner's Python executable. |
| `json_keys` | Read a JSON object and require exactly the listed top-level keys, regardless of their values. Combine it with `json_subset` when a field such as a command string may vary. |
| `json_subset` | Read a JSON file and require the expected object subset recursively. Extra object keys are allowed. |
| `json_exact` | Read a JSON file and require exact equality with the expected object. Use this for exact artifact schemas. |
| `file_regex` | Require a regular expression in a workspace file. |
| `file_exists` | Require a regular workspace file. |
| `tool_use` | Require a matching tool event in the JSONL stream. Use for behavioral evidence requested by the task, not for a rigid implementation path; include equivalent execution tools such as `bash`, `codemode`, and OMP's `eval` rather than requiring one harness's name. `require_success` rejects error results, and `output_regex` inspects the structured result. |

Write tasks so the reference solution can pass without editing protected inputs. Put exact output schemas in visible instructions, including the meaning of aggregate fields such as counts versus lists, put hidden edge cases in `grader/`, and make the empty workspace fail every weighted case. Hidden checks may enforce exact controlled strings, evidence minimality, or structural requirements only when the visible instructions state those exact values or criteria. Prefer externally observable probes over private implementation state; undisclosed implementation shape or arbitrary output wording is specification ambiguity, not a model failure. Validate with:

```sh
python3 scripts/harness_bench.py --validate --tasks task-id
```

The design sources and trade-offs are in `docs/research/harness-bench-evals.md`. The external hard-benchmark comparison path informed by Artificial Analysis is in `docs/research/artificial-analysis-coding-evals.md`; the implemented Terminal-Bench comparison runner is documented in `docs/terminal-bench.md`.
