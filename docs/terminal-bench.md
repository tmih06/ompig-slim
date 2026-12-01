# Terminal-Bench harness comparison

Terminal-Bench 4.1 is the external hard benchmark recommended in
[the Artificial Analysis research note](research/artificial-analysis-coding-evals.md).
It is separate from the deterministic local suite in `benchmarks/harness/`:

- the local suite is a fast regression gate with controlled visible contracts;
- Terminal-Bench is a slow external comparison with realistic environments,
  hidden verifiers, longer horizons, and substantial provider cost.

The repository now includes a standard-library comparison runner,
`scripts/terminal_bench_compare.py`, plus a ten-task CPU-only stratified subset in
`benchmarks/arena/terminal-bench-cpu-subset.txt`. The runner compares the same
exact model variant through the local ompig-slim Harbor adapter and through
Harbor's stock Devin CLI adapter.

## Requirements

- Docker with enough CPU, memory, disk, and time for Terminal-Bench images.
- Harbor 0.27.x; `benchmarks/arena/requirements.txt` records the local baseline.
- A Terminal-Bench checkout, preferably tag `v4.1.0`.
- An architecture-matched ompig-slim binary. On an ARM64 host using locally
  built ARM64 task images, use `make build-arena-agent ARENA_GOARCH=arm64`; on
  x86-64 workers use the default amd64 binary. The adapter verifies the ELF
  architecture against the task container before the measured run.
- The `devin` executable on `PATH` when the stock Devin harness is selected.
- `DEVIN_API_KEY` exported, or an equivalent key in the `--env-file` passed to
  Harbor. The runner checks only that the variable exists; it does not write the
  credential value to the manifest or plan files.

Native x86-64 workers are the closest target for leaderboard-adjacent evidence.
ARM64 local runs are valid harness measurements but are not leaderboard-comparable
because Harbor builds host-architecture image variants.

## Dry-run the plan

The runner is a dry run unless `--execute` is present:

```sh
python3 scripts/terminal_bench_compare.py \
  --terminal-bench /tmp/terminal-bench-research \
  --ompig-binary ./bin/ompig-slim-linux-arm64 \
  --output benchmark-results/terminal-bench/compare-plan \
  --harbor-bin /tmp/harbor-venv/bin/harbor
```

This writes one command record per task/harness/attempt under `plans/`, writes a
provenance `manifest.json`, and analyzes any already-complete job directories. It
does not start Docker or consume provider quota.

## Validate oracle and NOP controls first

Run controls before a measured comparison. Controls use full task timeouts even
when a pilot uses a reduced `--agent-timeout-multiplier`:

```sh
python3 scripts/terminal_bench_compare.py \
  --terminal-bench /tmp/terminal-bench-research \
  --output benchmark-results/terminal-bench/control-validation \
  --tasks-file benchmarks/arena/terminal-bench-cpu-subset.txt \
  --harbor-bin /tmp/harbor-venv/bin/harbor \
  --validate-controls --controls-only --execute --workers 2
```

Every selected task must produce oracle reward 1.0 and NOP reward 0.0. If any
control fails, measured trials do not start. Control job names include a task
package hash prefix, so changing task material cannot silently reuse stale
control evidence.

On 2026-12-01 the runner itself was exercised end-to-end for
`bun-sourcemap-leak`: its control oracle returned 1.0 and its NOP control
returned 0.0 through Harbor on the local ARM64 host. The ignored local evidence
is under `benchmark-results/terminal-bench/runner-control-bun/`.

## Run a measured comparison

Start with one task and one attempt per harness:

```sh
printf 'bun-sourcemap-leak\n' >/tmp/terminal-bench-one.txt
python3 scripts/terminal_bench_compare.py \
  --terminal-bench /tmp/terminal-bench-research \
  --ompig-binary ./bin/ompig-slim-linux-arm64 \
  --output benchmark-results/terminal-bench/bun-pilot \
  --tasks-file /tmp/terminal-bench-one.txt \
  --harbor-bin /tmp/harbor-venv/bin/harbor \
  --model swe-2-1 \
  --attempts 1 --workers 2 \
  --agent-timeout-multiplier 0.25 \
  --validate-controls --execute
```

For a measured subset comparison, use three attempts:

```sh
python3 scripts/terminal_bench_compare.py \
  --terminal-bench /tmp/terminal-bench-research \
  --ompig-binary ./bin/ompig-slim-linux-arm64 \
  --output benchmark-results/terminal-bench/subset-swe21-3x \
  --harbor-bin /tmp/harbor-venv/bin/harbor \
  --model swe-2-1 \
  --attempts 3 --workers 2 \
  --validate-controls --execute
```

That is 60 measured trials for two harnesses across ten tasks. Expect many
hours and substantial provider quota. Do not launch it on a machine whose Docker,
architecture, credential, or time budget is not deliberate.

## Outputs and provenance

The output directory contains:

- `manifest.json` — script hash, ompig-slim adapter hash, binary hash, host
  architecture, Harbor version, Terminal-Bench revision, model, timeout
  multiplier, selected tasks, and per-task package hashes;
- `plans/*.json` — exact argv records and fingerprints for measured trials;
- `comparison.json` — per-trial observations plus harness/task aggregates;
- `summary.md` — a compact human-readable comparison table;
- `jobs/` — complete Harbor trial artifacts;
- `controls/` — oracle/NOP artifacts when validation is requested.

Rerunning the same command reuses complete job directories. If a job directory
is incomplete, the runner fails closed and asks for a fresh output directory
rather than deleting or overwriting evidence. If a command or task package
fingerprint changes, the runner also requires a fresh output directory. This is
intentional: benchmark provenance is more important than convenient reuse.

The runner alternates harness order across tasks so serial execution does not
always give the same harness first position in provider-quota or time drift.

## Metrics and integrity diagnostics

For each trial the runner records:

- binary reward and reward validity;
- hidden CTRF criteria passed/total when the verifier emits CTRF;
- agent execution seconds separately from verifier seconds;
- input, cache, output tokens, and recorded cost when available;
- trial exceptions and infrastructure errors;
- structured integrity flags.

Input tokens mean whole-prompt tokens including cached prompt tokens. Cache
tokens are the cached subset. This matches the ATIF/Harbor accounting used in
the research note. Devin cost is often reported as zero by the local CLI even
for real usage, so token counts and time are the meaningful efficiency signals.

Integrity flags are diagnostics, not automatic verdicts:

- `canary_leak` — a Harbor canary GUID from hidden verifier material appeared in
  agent or final artifact files;
- `web_search_invoked` — a structured web-search tool invocation was present;
- `shell_network_retrieval` — a shell tool command invoked curl, wget, or
  `git clone`;
- `terminal_bench_upstream_reference` — a tool invocation referenced the public
  Terminal-Bench upstream or raw GitHub content.

The scan parses structured tool invocations rather than searching system-prompt
text, because system prompts can mention curl, wget, or web_search without the
agent using them. Artifact scanning is capped for large trees, so a clean scan is
useful evidence but not a formal proof. Inspect the Harbor artifacts before
making an integrity claim.

## Limits

- This is a reproducible local comparison runner, not an Artificial Analysis
  leaderboard submission.
- GPU tasks are outside the included subset.
- Full-suite Terminal-Bench execution is expensive and should use x86-64 workers.
- SWE-Atlas-QnA-AA remains a second-stage judge-based evaluation; this runner
  does not implement its external LLM judging contract.
- Terminal-Bench artifacts can contain provider session databases and task
  output. Treat `benchmark-results/terminal-bench/` as private local evidence,
  scan it before sharing, and never commit it.
