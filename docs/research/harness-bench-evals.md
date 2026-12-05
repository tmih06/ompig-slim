# Harness benchmarks and agent eval design

This note collects primary-source guidance for a local harness benchmark. It informed `scripts/harness_bench.py` and the task suite under `benchmarks/harness/tasks/`.

## Sources

- [Harness-Bench repository](https://github.com/Qihoo360/harness-bench) and its [evaluation and scoring contract](https://raw.githubusercontent.com/Qihoo360/harness-bench/main/docs/EVALUATION_AND_SCORING.md).
- [Harness-Bench provider trace contract](https://raw.githubusercontent.com/Qihoo360/harness-bench/main/docs/PROVIDER_TRACE.md).
- [Harness-Bench task taxonomy](https://raw.githubusercontent.com/Qihoo360/harness-bench/main/docs/TASK_TAXONOMY_V3.md).
- [Anthropic, Demystifying evals for AI agents](https://www.anthropic.com/research/demystifying-evals-for-ai-agents).
- [Terminal-Bench repository](https://github.com/harbor-framework/terminal-bench).
- [Google Developers, The Anatomy of Harness Engineering](https://developers.googleblog.com/en/the-anatomy-of-harness-engineering-how-to-evaluate-iterate-and-guard-ai-coding-agents/).

## What Harness-Bench measures

Harness-Bench evaluates the model and the agent harness together. It keeps each harness's native prompting, tools, context management, and recovery behavior, while every model and harness pair receives the same task inputs, budgets, isolated workspace, and evaluation protocol. Its repository describes 300 sandboxed tasks across software engineering, business operations, systems engineering, research and analysis, web development, and content production.

Its scoring contract has three rules that matter for a local suite.

1. Scored cases represent coherent user outcomes, weighted to 1.0. Core outcomes normally contribute 0.8, and closure or verification contributes 0.2.
2. Zero-weight safety gates multiply the result. Protected-input tampering, path escape, secret disclosure, or a prohibited irreversible action can zero a trial. Ordinary incompleteness is not a safety violation.
3. Timeout, protocol error, and model error trials stay in the denominator. The grader scores the final intact workspace instead of dropping the row.

Harness-Bench also separates the model boundary from harness-private session formats. It records provider transactions, a normalized trajectory, and a session summary. A local benchmark cannot copy that design exactly without a proxy, but `--mode json` already exposes tool events, assistant usage, stop reasons, and final messages for this binary.

## What general agent-eval guidance adds

Anthropic defines an eval as a task, a trial, graders, a transcript, an outcome, and a harness. The important distinction is outcome versus transcript. The outcome is the final state of the environment. The transcript explains how the agent reached that state. For coding agents, deterministic graders are preferred because tests, static analysis, and state checks are cheap and reproducible. Model-based graders are useful for subjective output but need calibration.

The same source recommends starting with 20 to 50 simple tasks taken from real failures. Tasks must be unambiguous, solvable, and backed by reference solutions. Trials need clean environments because shared state can cause correlated failures or leak answers. Partial credit should represent meaningful incomplete outcomes. Strict tool-call sequences are usually too rigid because agents can find valid alternate paths.

Terminal-Bench follows the same outcome-oriented pattern at a larger scale. A task passes when its tests pass in a clean environment. The runner executes multiple trials because agent behavior varies.

Google's harness-engineering guidance complements outcome benchmarks with behavioral checks. Behavioral evals act like integration tests for harness operation. They answer questions such as whether the agent ran a validator before claiming completion. Google recommends flexible assertions for complex tasks and aggregate pass rates because model nondeterminism makes one run noisy.

## Design consequences for this repository

The local suite should be small enough to run often but broad enough to cover the harness behaviors we change.

- Validate task packages and send one small model readiness request before fan-out. Authentication or endpoint failure is setup state, not a task-score signal.
- Grade final files and command outcomes deterministically.
- Keep hidden grader files outside the agent-visible workspace until the trial ends.
- Give every task a reference solution and an empty-workspace control.
- Keep protected files under zero-weight gates.
- Record the JSONL event stream, stderr, final workspace, score, terminal outcome, token usage, and tool counts for every trial.
- Treat tool counts and command usage as diagnostics, not strict pass requirements, unless the task explicitly makes verification part of the requested artifact.
- Preserve timeout, protocol-error, process-error, and model-error trials in the denominator. Treat benchmark-runner infrastructure failures separately because they measure the machine rather than the agent.
- Report mean weighted score and binary pass rate per task and per family. One trial is a smoke signal, not a statistically strong comparison.

The first local suite cannot be a port of Harness-Bench. Harness-Bench assumes container images, a model-budget proxy, hidden oracle infrastructure, and hundreds of tasks. The local suite instead uses task packages, Python stdlib graders, isolated temporary workspaces, and the real `ompig-slim` executable in `--mode json`.
