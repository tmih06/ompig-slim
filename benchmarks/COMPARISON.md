# Benchmark comparison

This report summarizes the checked-in measurements in [`evidence/`](evidence/).
For the full harness definition, limitations, and reproduction commands, see
[`docs/benchmarks.md`](../docs/benchmarks.md).

## Live Muse Ember outcome comparison

Measured with `opencode-go/muse-ember-1.1-free` at maximum thinking effort on the
30 deterministic tasks in `benchmarks/harness/tasks`: five repetitions per task
and harness, 150 scored trials per harness. The literal `max` level is the
highest rung in all three CLIs' shared thinking ladder, above `xhigh`. Each trial
used an isolated profile and workspace, hidden weighted graders, protected-file
gates, and web search disabled. Pi-compatible trials used the runner's bounded
retry settings. The measured OMP compatibility wrapper was created before OMP
retry translation existed, so those outcome trials kept OMP's own retry defaults.
Mean score and task pass rate weight tasks equally; time and token columns are
medians of per-task medians. Total tokens include cache reads.

Timeout, model-error, and process-error terminals remain scored; provider-quota
and infrastructure terminals were treated as unscored capacity interruptions and
repaired at the same repetition indices after the provider reset instead of
being counted as agent failures. The comparison measures harnesses as shipped:
system prompts, local tool implementations, compaction, recovery, and features
such as OMP/ompig-slim's `todo` tool remain harness differences rather than
controlled variables. Outcome task times are directional only because the three
live harness batches shared one provider quota and much of the same host CPU; use
the synthetic benchmark below for controlled harness timing.

| Harness | Mean score | Median task score | Task pass rate | Passed trials | Median task agent time | Median task total tokens | Total tokens | Tool errors |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| ompig-slim 0.3.1 | 0.999 | 1.000 | 99.3% | 149/150 | 25.6s | 93,548 | 73,028,661 | 44 |
| OMP 19.5.0 | 0.999 | 1.000 | 99.3% | 149/150 | 28.5s | 120,169 | 63,592,751 | 31 |
| Pi 1.9.1 | 0.998 | 1.000 | 99.3% | 149/150 | 23.2s | 56,584 | 66,266,195 | 26 |

| Harness | Core mean/pass | Hard mean/pass | Frontier mean/pass |
|---|---:|---:|---:|
| ompig-slim 0.3.1 | 1.000/100% | 1.000/100% | 0.995/95% |
| OMP 19.5.0 | 1.000/100% | 1.000/100% | 0.995/95% |
| Pi 1.9.1 | 1.000/100% | 1.000/100% | 0.988/95% |

| Harness | Task | Repetition | Score | Terminal | Failed weighted cases |
|---|---|---:|---:|---|---|
| ompig-slim 0.3.1 | `mica-interpreter` | 2 | 0.90 | completed | syntax (0.1) |
| OMP 19.5.0 | `mica-interpreter` | 1 | 0.90 | completed | syntax (0.1) |
| Pi 1.9.1 | `cron-dst-schedule` | 4 | 0.75 | completed | fields (0.25) |

The most important outcome result is saturation: with this model and task set,
all three harnesses are close to ceiling, so small mean/pass differences are
single-trial edges rather than a robust quality ranking. The harness-dependent
efficiency differences are clearer: compare median task time, total tokens, and
tool errors alongside the controlled synthetic harness overhead below.

Methodological notes:

- Repetition 1 came from the initial full pass; repetitions 2-5 came from a
  later four-trial pass plus exact-index repair runs for quota-interrupted
  trials. Preserved workspaces and event streams were rescored with the
  corrected checked-in task definitions. That correction changed only two OMP
  `implement-csv-summary` trials from 0.80 to 1.00; it removed a grader false
  negative and did not alter what agents had done.
- The live harness batches ran concurrently against one free provider account.
  Repetition 1 used two workers per harness, repetitions 2-5 used three, and
  repair runs used two, so wall time includes provider and machine contention.
  Treat live timing as a coarse efficiency signal; the serial synthetic
  benchmark below is the controlled harness-overhead measurement.
- The measured OMP outcome trials used a thin compatibility wrapper because OMP
  does not accept Pi-only disable flags. The wrapper invoked the same OMP 19.5.0
  entrypoint with equivalent native headless flags and web search disabled. No
  `browser`, `computer`, `web_search`, or MCP tool calls appear in the measured
  OMP event streams. The runner now also supports OMP directly through
  `--cli-flavor omp` for future measurements.
- Tool errors are tool results marked as errors, including expected failing test
  commands while an agent debugs; they are not necessarily harness crashes.
- Raw evidence is compacted in
  [`evidence/harness-muse-max-five-trials.json`](evidence/harness-muse-max-five-trials.json);
  it preserves per-trial outcomes, usage, terminal causes, task hashes, runner
  hashes, and failed weighted cases without committing bulky workspaces or event
  streams.

## CLI comparison

The CLI results use a synthetic loopback OpenAI-compatible model, not a real
model or provider. The workload is the same for each implementation: a
120-turn persisted session followed by a fresh process resuming that session
for 12 more turns. Values below are medians of five measured runs after one
warmup on Linux x86-64 with eight reported CPUs. Timing and memory are workload-
and host-specific, not universal performance guarantees.

### Long session

| CLI | Ready (ms) | Turn median (ms) | Turn p95 (ms) | Turns/s | Peak RSS (MiB) | CPU (user + system, s) |
|---|---:|---:|---:|---:|---:|---:|
| ompig-slim 0.3.1 | 50.2 | 13.4 | 24.5 | 68.87 | 85.2 | 0.84 |
| OMP 19.5.0 | 1308.4 | 25.5 | 40.7 | 25.50 | 853.8 | 6.52 |
| Pi 1.9.1 | 527.9 | 19.8 | 31.6 | 48.45 | 458.2 | 3.34 |

### Resumed session

| CLI | Ready (ms) | Turn median (ms) | Turn p95 (ms) | Turns/s | Peak RSS (MiB) | CPU (user + system, s) |
|---|---:|---:|---:|---:|---:|---:|
| ompig-slim 0.3.1 | 79.2 | 21.9 | 32.5 | 43.63 | 84.3 | 0.21 |
| OMP 19.5.0 | 1916.1 | 40.6 | 212.8 | 15.43 | 584.0 | 3.47 |
| Pi 1.9.1 | 543.2 | 38.0 | 132.9 | 21.64 | 292.3 | 1.39 |

These 2026-12-12 measurements use isolated local profiles, not the machine's
configured remote broker. Fresh HOME/profile directories and an environment
allowlist exclude saved broker configuration, broker URL/token and credentials;
only the loopback model is contacted. All native features remain enabled.

In this workload ompig-slim has the lowest ready time, median turn latency,
CPU, and sampled peak RSS in both modes: 13.4 ms in the long session and 21.9 ms
after resume, compared with Pi's 19.8/38.0 ms and OMP's 25.5/40.6 ms.
ompig-slim starts about 10.5x faster than Pi and 26.0x faster than OMP in the
long session, with about 5.4x lower peak RSS than Pi and 10.0x lower than OMP.
OMP's breakaway daemon is not a descendant of the measured
CLI, so its RSS/CPU are not attributed in those columns; startup and turn timings
still include daemon work that blocks the session.

A historical five-run local before/after comparison on Linux arm64, both sides
built from the same base, measured ready time 582.8 → 121.3 ms, long turns
53.7 → 20.6 ms, resumed turns 191.8 → 32.5 ms, and long peak RSS
570.4 → 177.7 MiB. The changes remove eager unrelated catalog decoding,
full-history loop-guard previews, todo serialization of irrelevant answers, and
repeated resumed-context decoding. See
[`docs/benchmarks.md`](../docs/benchmarks.md#local-mode-optimization) for contracts
and trade-offs, and [`local-optimization.json`](evidence/local-optimization.json)
for both sides' runs and allocation counters.

### Installed footprint

The footprint measurement counts the entrypoint, installed dependencies, and
required interpreter; it excludes shared system libraries. Compressed sizes
are a single gzip level-6 stream over sorted files, not release archive sizes.

| CLI | Entrypoint (MB) | Dependencies (MB) | Runtime (MB) | Total installed (MB) | Total gzip (MB) |
|---|---:|---:|---:|---:|---:|
| ompig-slim 0.3.1 | 83.9 | 0 | 0 | 83.9 | 36.2 |
| OMP 19.5.0 | 21.3 | 346.4 | 107.3 | 475.0 | 170.9 |
| Pi 1.9.1 | 0.0002 | 125.6 | 123.7 | 249.3 | 70.2 |

On this host, the self-contained ompig-slim executable uses about 5.7x less
installed space than OMP and 3.0x less than Pi. Its compressed total is about
4.7x smaller than OMP's and 1.9x smaller than Pi's. Entrypoint sizes alone are
not an equivalent distribution comparison: OMP and Pi also require their
runtime and dependency trees.

## Go-side optimizations

The remaining evidence concerns internal paths, not additional OMP/Pi comparisons.
The scanner table is a historical optimization retest; the allocation table
compares the pre-optimization 0.1.5 build with the earlier local-mode optimized
build, before PR #203.

### Transcript and hook reuse

PR [#203](https://github.com/tmih06/ompig-slim/pull/203) reuses immutable
transcript, hook-context, projection, and bundled-rule work across headless
turns. The table compares merge parent `cf3744c` with squash-merged commit
`2d42cc9` on the synthetic 120-turn/12-resume-turn workload, using medians of
three measured runs after one warmup on Linux x86-64. Raw data is retained in
[`transcript-rule-reuse.json`](evidence/transcript-rule-reuse.json).

| Metric | Before | After | Change |
|---|---:|---:|---:|
| Long median turn | 37.5 ms | 14.3 ms | 2.62x faster |
| Long p95 turn | 65.0 ms | 24.3 ms | 2.68x faster |
| Long throughput | 27.6 turns/s | 66.9 turns/s | +142.4% |
| Long CPU | 2.40 s | 0.88 s | -63.3% |
| Long peak RSS | 124.5 MiB | 84.2 MiB | -32.3% |
| Resume median turn | 61.3 ms | 20.4 ms | 3.01x faster |
| Resume throughput | 15.7 turns/s | 44.6 turns/s | +183.6% |
| Resume CPU | 0.52 s | 0.17 s | -66.1% |
| Resume peak RSS | 117.6 MiB | 84.2 MiB | -28.4% |

One instrumented long-session run per binary measured 933,842,680 →
155,960,632 allocated bytes (5.99x less) and 7,329,613 → 1,017,171 allocated
objects (7.21x fewer). Startup did not improve; three launches are too noisy
for a regression claim, and no startup speedup is claimed. The measured
entrypoint grew by 16,384 bytes (+0.020%); this optimization reduces per-turn
work, not binary size.

### Canonical JSON scan

Five `-benchmem` samples of the canonical-session benchmark are retained in
[`canonical-before.txt`](evidence/canonical-before.txt) and
[`canonical-after.txt`](evidence/canonical-after.txt). The table reports the
median sample for each case.

| Payload | Before (ns/op) | After (ns/op) | Speedup | Allocations/op (before → after) |
|---|---:|---:|---:|---:|
| Short frame | 412.6 | 223.5 | 1.85x | 0 → 0 |
| Source file | 15,608 | 4,863 | 3.21x | 0 → 0 |
| Large history | 2,712,432 | 671,374 | 4.04x | 0 → 0 |

This demonstrates a substantial improvement in the targeted canonical JSON
scanner, especially for larger payloads. It is a microbenchmark result, not
proof that the change alone improved whole-CLI performance.

### Session allocation profile

Two runs per binary over 200 turns in one persisted local RPC session, with
`--profile heap allocs metrics`. Values are medians from
[`session-allocations.json`](evidence/session-allocations.json); before is the
pre-optimization 0.1.5 build, after includes the local-mode optimizations.

| Metric | Before | After | Change |
|---|---:|---:|---:|
| Allocated bytes | 2,035,209,252 | 342,866,792 | -83.2% |
| GC cycles | 17 | 15 | -11.8% |
| Mapped bytes | 310,982,984 | 66,291,992 | -78.7% |
| Live heap at exit | 49,834,728 | 8,866,632 | -82.2% |
| Peak RSS | 353,699,840 | 105,918,464 | -70.1% |

The loop guard now explicitly requests a turn summary, so the host need not
project/decode the entire transcript for it. Ordinary extensions keep their
full-context contract. The todo reminder skips non-todo decoded messages before
serializing them, and resumed active-context reads retain decoded entries rather
than repeatedly reading and parsing the same file-backed prefix. No credentials
or remote-broker responses are cached by these changes.

## Evidence and caveats

- [`harness-muse-max-five-trials.json`](evidence/harness-muse-max-five-trials.json)
  retains compact per-trial outcomes, usage, terminal causes, source run IDs,
  runner hashes, and task-package hashes for the live comparison.
- [`local-metrics.json`](evidence/local-metrics.json) retains the per-run CLI
  metrics, versions, executable hashes, and benchmark parameters from the
  120-turn comparison above.
- [`footprint.json`](evidence/footprint.json) records footprint counts, binary
  sections, compression alternatives, and the command that produced them.
  Distribution sizes describe the optimized build; section/compression and x64
  archive experiments are explicitly labeled historical pre-optimization data.
- [`docs/benchmarks.md`](../docs/benchmarks.md) describes the workload,
  measurement definitions, limitations, and commands to reproduce the runs.
- The synthetic performance results cover a synthetic headless workload. They
  do not compare model quality, provider latency, interactive terminal
  behavior, or every feature and extension workload.
