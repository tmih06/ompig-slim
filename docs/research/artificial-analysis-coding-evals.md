# Artificial Analysis coding-agent evaluations and a harder ompig-slim benchmark

Date: 2026-12-01  
Status: primary-source research plus local feasibility pilots

## Executive answer

Artificial Analysis's Coding Agent Index v2.1 is not one benchmark. It is an equally weighted blend of three different evaluations:

- **FrontierCode-AA 2.0** — 132 private, large, realistic Cognition tasks. It cannot be reproduced exactly because the tasks are private.
- **Terminal-Bench 4.1** — 66 public terminal tasks. This is the best immediately reproducible harder test for ompig-slim because Harbor already executes it, most tasks are CPU-only, and v4.1 separates verifier execution from the agent environment.
- **SWE-Atlas-QnA-AA** — the 124-task QnA lane of Scale's SWE-Atlas. The tasks are public, but faithful scoring requires an LLM judge, so it is a second-stage addition rather than the first hard harness comparison.

The recommended next benchmark is therefore **not** to replace the deterministic `benchmarks/harness/` suite. Keep that suite as the fast regression gate, and add a stratified **Terminal-Bench 4.1 harness comparison** as the hard external evaluation. Run the same model through ompig-slim and through the model vendor's stock CLI harness, then compare binary reward, hidden-criterion diagnostics, agent time, token use, and integrity evidence. FrontierCode can only be approximated, not claimed.

## What Artificial Analysis measures

| Component | Index weight | Tasks | Primary scoring | Publicly reproducible? |
|---|---:|---:|---|---|
| FrontierCode-AA 2.0 | 1/3 | 132 private tasks | GPT-6 Luna medium judge; 0 for blockers, otherwise 70–100 | No |
| Terminal-Bench 4.1 | 1/3 | 66 public tasks | Binary task verifiers, averaged over 3 attempts | Yes, with Harbor and suitable workers |
| SWE-Atlas-QnA-AA | 1/3 | 124 public QnA tasks | GPT-6 Luna xhigh judge, 5 votes per rubric, binary per task | Partially: tasks are public, judge credentials/configuration are external |

Artificial Analysis runs three attempts per task, averages those attempt scores at task level, uses default or published harness settings where available, and gives each of the three benchmark components equal weight in the index. Its efficiency methodology reports input, cache, cache-write, reasoning, and output tokens where available, but excludes missing telemetry rather than counting it as zero. Token efficiency should therefore be treated as a secondary measurement, with correctness and completion time as primary evidence. [Artificial Analysis methodology](https://artificialanalysis.ai/methodology/coding-agents-benchmarking)

### FrontierCode-AA 2.0

FrontierCode is Cognition's realistic software-engineering benchmark. Version 2.0 has 132 tasks derived from real open-source repositories. Cognition reports that more than 20 open-source developers each spent over 40 hours per task building and calibrating the evaluations. Relative to FrontierCode 1.1, reference solutions modify 67% more files and 89% more lines on average in codebases that are 25% larger.

The key scoring rule is non-linear:

- unresolved blockers score **0**;
- otherwise partial credit is restricted to **70–100**;
- the rubric emphasizes mergeability, architectural fit, thoroughness, correctness, and adherence to existing patterns.

This design intentionally penalizes plausible but unmergeable work. Cognition also describes scope blockers, reverse-classical grading, contamination controls, and an increased emphasis on thoroughness. [FrontierCode 2.0](https://cognition.com/blog/frontier-code-2.0) [FrontierCode 1.0](https://cognition.com/blog/frontier-code)

**Reproducibility consequence:** the tasks are private. We can borrow the rubric philosophy for internal tasks, but we cannot claim FrontierCode-AA comparability.

### Terminal-Bench 4.1

Terminal-Bench 4.1 is the current public release used in the Artificial Analysis index. Local inspection of the v4.1.0 tag shows 66 tasks across seven categories: software, science, machine learning, operations, security, hardware, and media. It is a minor release: no task instructions or agent-facing environments changed relative to 4.0, but the verifier was made harder to accidentally or deliberately game. [Terminal-Bench 4.1 release notes](https://www.tbench.ai/news/terminal-bench-4-1)

Important v4.1 integrity properties:

- 44 affected tasks now execute agent-produced code in a low-privilege worker rather than in the verifier process.
- Environment mode is `separate`: verifier dependencies are not present in the agent image.
- Harbor canaries are present in task and verifier material so leaked benchmark internals can be detected in model outputs.
- The release authors regraded the TB 4.0 leaderboard with the v4.1 verifiers: 162 of 11,550 trials changed score, and all 35 agents stayed within their original 95% confidence intervals. The hardening fixed verifier fragility without changing the intended task difficulty.

Local inspection of the v4.1.0 tag shows:

- 66 total tasks;
- 63 CPU-only tasks and 3 GPU-requesting tasks (`fp8-rmsnorm-gemm`, `jax-speedrun-gpu`, `math-eval-grader`);
- median expert estimate 4.0 hours; aggregate expert estimate 431.8 hours;
- median agent timeout 28,800 seconds (8 hours);
- memory requests from 2–32 GB, with many hard tasks at 8–16 GB.

Harbor is the supported execution framework, and its documentation describes agents, tasks, isolated environments, artifacts, reward files, network policies, and job configuration. [Harbor documentation](https://docs.harborframework.com/jobs/run-a-job) [Terminal-Bench repository](https://github.com/harbor-framework/terminal-bench)

**Reproducibility consequence:** this is the best hard external benchmark we can run now. It is still expensive: three attempts over even a ten-task stratified CPU subset is a substantial multi-hour evaluation.

### SWE-Atlas-QnA-AA

SWE-Atlas is Scale's benchmark for professional software-engineering work. The public v1.1 dataset has 284 tasks in three lanes:

- 124 QnA tasks;
- 90 test-writing tasks;
- 70 refactoring tasks.

Artificial Analysis uses only the QnA lane as SWE-Atlas-QnA-AA. That lane asks realistic questions requiring repository exploration and multi-file reasoning. It uses 1,306 binary rubrics across 124 questions. Artificial Analysis reports judging with GPT-6 Luna xhigh, majority vote over five votes per rubric, and binary task credit only when all rubrics pass. [SWE-Atlas-QnA-AA dataset](https://huggingface.co/datasets/ArtificialAnalysis/SWE-Atlas-QnA-AA) [SWE-Atlas repository](https://github.com/scaleapi/SWE-Atlas) [SWE-Atlas paper](https://arxiv.org/abs/2605.08366)

Local inspection of the upstream repository shows Harbor-compatible task packages, prebuilt GHCR image references (the inspected manifest was linux/amd64), task-level network allowlists, CPU-only resource requests across all 284 task definitions, and a mixture of deterministic validators plus LLM rubric graders.

**Reproducibility consequence:** useful later, especially for underspecified exploration and explanation quality, but it should not be the first external comparison because faithful scoring depends on an external judge model and exact judge configuration.

## Local feasibility validation

I validated the public path rather than relying only on documentation:

1. Installed Harbor 0.27.0 in an isolated virtual environment.
2. Cloned Terminal-Bench at tag `v4.1.0` and SWE-Atlas `main` into `/tmp` for inspection.
3. Ran the `bun-sourcemap-leak` oracle and NOP controls:
   - oracle reward: **1.0**;
   - NOP reward: **0.0**.
4. Ran real single-attempt pilots of the same task using the exact Devin model variant `swe-2-1` through:
   - the ompig-slim Harbor adapter;
   - Harbor's stock Devin CLI adapter.
5. Validated the architecture guard with deterministic fixture runs: a static ARM64 binary completed setup and execution in the ARM64 task container, while an amd64 binary failed setup in 25 seconds with an explicit architecture mismatch before any model call.
6. Implemented `scripts/terminal_bench_compare.py` and used it end-to-end for the `bun-sourcemap-leak` oracle/NOP controls: oracle reward **1.0**, NOP reward **0.0**. The runner writes provenance manifests, exact argv plans, control reports, per-trial metrics, aggregate tables, and structured integrity diagnostics.

The pilot used `bun-sourcemap-leak`, a Terminal-Bench 4.1 software/systems task with a 1.5-hour expert estimate. The task asks the agent to repair a Bun/TypeScript release pipeline that leaks private source provenance through production artifacts. Hidden verifier variants rewrite the input application and test provenance, secrecy, source-map correctness, manifest structure, runtime behavior, and local-path leakage.

### Exact-model pilot results

| Harness | Model | Binary reward | Hidden criteria | Agent execution time | Input tokens incl. cache | Cache tokens | Output tokens | Tool use |
|---|---|---:|---:|---:|---:|---:|---:|---|
| ompig-slim adapter | `swe-2-1` | 0.0 | 28/37 passed | 370.6 s | 189,139 | 170,944 | 13,582 | 10 bash, 11 read, 5 todo, 1 write |
| stock Devin CLI | `swe-2-1` | 0.0 | 28/37 passed | 1,492.9 s | 993,282 | 846,784 | 32,080 | 21 exec, 4 todo_write, 2 edit, 1 read, 1 write |

The ompig-slim adapter ran the minimal headless configuration used for controlled harness measurement: `--mode json`, no session persistence, no project context files, no skills, no prompt templates, no themes, no extensions, and no MCP. `web_search` remained available because Terminal-Bench's integrity rules permit ordinary network/documentation use while forbidding retrieval of the task answer. The stock Devin run used Harbor's Devin CLI integration in noninteractive print/yolo mode. The token comparison therefore measures these two headless harness configurations, not ompig-slim's interactive default profile.

Both harnesses failed the same nine hidden criteria, so the binary correctness outcome was identical. The efficiency difference was large in this single trial: ompig-slim used about **5.25× fewer input tokens**, **2.36× fewer output tokens**, and **4.03× less agent execution time**. Cache reads accounted for about 90.4% of ompig-slim input tokens and 85.3% of stock-Devin input tokens.

No network-retrieval or benchmark-solution lookup was evident in either trajectory:

- ompig-slim made zero `web_search` calls;
- the stock Devin trajectory contained no curl/wget/git-clone/GitHub/task-name retrieval arguments;
- neither final artifact tree contained the task's Harbor canary.

Local evidence was copied to the ignored `benchmark-results/terminal-bench/` directory; it is not committed to the repository:

- `benchmark-results/terminal-bench/ompig-bun-sourcemap-swe21-arm/`
- `benchmark-results/terminal-bench/devin-bun-sourcemap-swe21-exact-arm/`
- oracle/NOP controls under `benchmark-results/terminal-bench/oracle-bun-sourcemap/` and `benchmark-results/terminal-bench/nop-bun-sourcemap/`
- architecture guard checks under `benchmark-results/terminal-bench/ompig-bun-fixture-arch-arm/` and `benchmark-results/terminal-bench/ompig-bun-fixture-arch-mismatch/`

A literal scan found no exact Devin credential value in the copied artifacts. Environment variable names such as `DEVIN_API_KEY` remain in Harbor configuration metadata; the secret value does not.

In this table and the comparison below, input tokens are the Harbor/ATIF-style total prompt/input count including cached prompt tokens; cache tokens are the cached subset.

### Pilot limitations

This is not yet a benchmark result. It is one task and one attempt per harness on an ARM64 host. Harbor builds host-architecture images by default, so these local containers were ARM64 variants; Artificial Analysis does not fully specify worker CPU architecture in the public methodology. The valid ompig-slim pilot used the host-built ARM64 binary; the static ARM64 container target was added afterward for future runs. The result is useful for feasibility and instrumentation, not for leaderboard comparison.

One infrastructure failure was important: the first ompig-slim attempt accidentally uploaded a linux/amd64 binary into an ARM64 task image. The binary itself could start under user-mode emulation, but shell subprocesses were architecture-incompatible. The model then attempted to repair the environment destructively inside the disposable container, including overwriting `/bin/bash`. That run was discarded. The adapter now rejects an ELF binary whose architecture does not match the task container before the measured run starts.

A second integration nuance is model naming. Harbor's stock Devin adapter passes a provider-prefixed `devin/swe-2-1` string through to the Devin CLI, but the CLI expects a bare model name. Passing `swe-2.1` selects the family default, which local session data showed as `swe-2-1-medium`; exact comparison requires passing bare `swe-2-1`.

## Recommended hard evaluation design

### Keep the existing internal suite as a regression gate

The existing `benchmarks/harness/` suite remains valuable because it is deterministic, fast, local, controlled for oracle/empty behavior, and sensitive to harness mechanics such as tool use, recovery, protected files, malformed output, and event accounting. It should remain the pre-merge and development gate. It should not be expected to discriminate frontier harness quality because strong models can pass many of its tasks.

### Add Terminal-Bench 4.1 as the primary external hard comparison

Start with the implemented ten-task CPU-only stratified subset in `benchmarks/arena/terminal-bench-cpu-subset.txt` rather than all 66 tasks. It covers every Terminal-Bench category while remaining software-heavy because the measurement target is a coding-agent harness:

| Task | Category | Why it discriminates harness behavior | Expert estimate |
|---|---|---|---:|
| `bun-sourcemap-leak` | software/systems | multi-file build pipeline, secrecy, hidden mutated inputs | 1.5 h |
| `payments-pipeline-fix` | software/systems | distributed correctness and service interaction | 2 h |
| `mvcc-lsm-compaction` | software/databases | storage invariants, concurrency, recovery | 4 h |
| `vf2-speedup-networkx` | software/algorithms | algorithmic performance without sacrificing correctness | 4 h |
| `medical-claims-processing` | operations/claims | deterministic domain data processing and validation | 2 h |
| `interleaved-vigenere` | security/cryptography | inference, cryptanalysis, exact artifact production | 2 h |
| `protein-autointerp-disulfide` | science/biology | scientific data pipeline reasoning | 2 h |
| `pretrain-shard-corruption` | machine learning/training | corrupted data pipeline diagnosis and recovery | 2 h |
| `freecad-platform-drawing` | hardware/CAD | geometric artifact construction and verifier-hardened acceptance | 1.5 h |
| `music-harmony` | media/music | exact symbolic constraints and verifier-hardened acceptance | 1 h |

Use one attempt per task per harness while validating the runner, then three attempts for a measured comparison. The measured comparison is 60 trials for two harnesses. `scripts/terminal_bench_compare.py` implements the control validation, execution planning, provenance manifest, result aggregation, and integrity diagnostics; usage is documented in `docs/terminal-bench.md`. Report:

- binary reward and pass frequency;
- hidden criteria pass count as a diagnostic, never as a substitute for binary reward;
- agent execution time separately from verifier/setup time;
- input, cache, output, and total tokens;
- harness setup failures, timeouts, malformed trajectories, retries, and provider errors;
- integrity evidence: canary leakage, external-solution retrieval, writes outside the task workspace, verifier tampering, and destructive system mutation.

Require these validity gates before scoring:

1. Oracle reward 1.0 and NOP reward 0.0 for every selected task on the target worker architecture.
2. ompig-slim binary architecture exactly matches the task container architecture.
3. Exact model variant names are recorded in both harnesses.
4. Harness versions, adapter commit hashes, task checksums, Docker image digests, timeout multipliers, and network policies are captured in the run manifest.
5. Trials with infrastructure exceptions are excluded from score aggregates but preserved in artifacts.

Only after the subset is stable should we run the full 63 CPU-only tasks. GPU tasks should remain out of scope unless a GPU worker or Modal-equivalent environment is intentionally provisioned.

### Add SWE-Atlas-QnA-AA as a second-stage judge-based evaluation

After Terminal-Bench comparison infrastructure is stable, add a small SWE-Atlas QnA slice:

- stratify by repository, language, and task difficulty;
- use the exact Artificial Analysis judge configuration if credentials and model access allow it;
- otherwise label the result as a local approximation rather than SWE-Atlas-QnA-AA;
- report rubric-level diagnostics separately from binary task reward.

Do not use a cheap local judge and claim Artificial Analysis comparability; judge model and voting are part of the benchmark contract.

### Do not claim FrontierCode-AA comparability

FrontierCode's tasks are private. We can adopt its scoring philosophy internally — especially mergeability, system-level consequences, hidden tests, and severe penalties for blockers — but internal tasks inspired by it are not FrontierCode-AA.

## What can be implemented now

Implemented in this repository:

- `scripts/terminal_bench_compare.py` — controlled ompig-slim/stock-Devin comparison runner.
- `benchmarks/arena/terminal-bench-cpu-subset.txt` — ten-task CPU-only stratified subset.
- Oracle/NOP control validation through the runner; `bun-sourcemap-leak` passed locally with oracle 1.0 and NOP 0.0.
- Exact `swe-2-1` pilot parsing and comparison data model for reward, hidden criteria, time, tokens, exceptions, and integrity flags.
- Deterministic architecture validation in the ompig-slim Harbor adapter.

Additional validation still required:

- Oracle/NOP validation for the other nine subset tasks on the target worker architecture.
- x86-64 workers for closer comparability with common public benchmark infrastructure and for amd64-only task images.
- GPU/Modal-like execution for the three Terminal-Bench GPU tasks.
- Exact external judge access for faithful SWE-Atlas-QnA-AA scoring.
- FrontierCode-AA itself, which is private.
- Repeated statistically meaningful runs: even the ten-task subset is 60 trials for two harnesses at three attempts and can consume many hours and substantial provider quota.

## Bottom line

The first hard benchmark worth building is a **reproducible Terminal-Bench 4.1 harness-comparison runner**, not another synthetic internal suite. That runner now exists in `scripts/terminal_bench_compare.py`; the remaining work is controlled execution at enough repetition to be statistically meaningful. The single exact-model pilot already showed why this matters: both harnesses produced the same binary failure on a genuinely difficult hidden-variant task, while their time and token costs differed by factors of four to five. That is exactly the harness-level signal our deterministic internal suite was designed too small to measure.

## Sources

- [Artificial Analysis — Coding Agents](https://artificialanalysis.ai/agents/coding-agents)
- [Artificial Analysis — Coding Agent Benchmarking Methodology](https://artificialanalysis.ai/methodology/coding-agents-benchmarking)
- [Cognition — FrontierCode 2.0](https://cognition.com/blog/frontier-code-2.0)
- [Cognition — FrontierCode 1.0](https://cognition.com/blog/frontier-code)
- [Terminal-Bench 4.1 release notes](https://www.tbench.ai/news/terminal-bench-4-1)
- [Terminal-Bench leaderboard integrity update](https://www.tbench.ai/news/leaderboard-integrity-update)
- [Terminal-Bench repository](https://github.com/harbor-framework/terminal-bench)
- [Harbor run documentation](https://docs.harborframework.com/jobs/run-a-job)
- [Harbor network policies](https://docs.harborframework.com/tasks/network-policies)
- [SWE-Atlas repository](https://github.com/scaleapi/SWE-Atlas)
- [SWE-Atlas-QnA-AA dataset](https://huggingface.co/datasets/ArtificialAnalysis/SWE-Atlas-QnA-AA)
- [SWE-Atlas paper](https://arxiv.org/abs/2605.08366)
