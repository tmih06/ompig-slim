# FrontierHarness Arena evaluation

[FrontierHarness Arena](https://arena.frontierharness.org/) evaluates coding-agent harnesses on the public Harbor dataset `frontier-harness-eval/frontier-harness-eval-lite`: 25 command-line tasks, four attempts per task and model in the published leaderboard. Harbor tasks are not the same shape as the local `benchmarks/harness/tasks/` suite. Each Arena task has an `instruction.md`, a Docker environment, an optional oracle solution, and verifier tests.

This repository has an optional Harbor adapter in `benchmarks/arena/`. It uploads a static Linux `ompig-slim` binary into each task container, verifies that the binary architecture matches the container architecture, runs it in `--mode json` with an isolated profile, records the raw event stream, and reports whole-prompt input tokens, output tokens, cache-read tokens, cost, and the final stop reason to Harbor. The same adapter is used by the harder Terminal-Bench comparison runner documented in [docs/terminal-bench.md](terminal-bench.md).

A local Harbor run is useful for task selection and adapter debugging. The official Arena participation path is Runta; submit only runs produced under the Arena rules.

## Install Harbor and download the dataset

Keep Harbor out of the project dependency tree:

```sh
python3 -m venv /tmp/harbor-venv
/tmp/harbor-venv/bin/pip install -r benchmarks/arena/requirements.txt
mkdir -p /tmp/frontier-harness-lite
cd /tmp/frontier-harness-lite
/tmp/harbor-venv/bin/harbor download frontier-harness-eval/frontier-harness-eval-lite
```

The download creates `/tmp/frontier-harness-lite/frontier-harness-eval-lite/<task>/`.

## Platform requirement

The published Arena images are `linux/amd64`. On an x86-64 host they run directly. On an ARM64 Linux host, install QEMU binfmt support first:

```sh
docker run --privileged --rm tonistiigi/binfmt --install amd64
```

This changes the host kernel's binfmt registrations; use a disposable benchmark machine or understand that before running it. Emulation is functional but not equivalent to the hosted x86 workers. In local validation, the `fix-git` oracle performed the correct Git recovery, but its verifier's `uvx` runner segfaulted under QEMU. Tasks whose verifiers use piped Python directly, including `fix-code-vulnerability` and `kv-store-grpc`, completed successfully. Prefer native x86-64 or hosted execution for measurements.

## Validate tasks with the oracle

Oracle runs do not use a model. They verify that Harbor, Docker, the task image, the reference action, and the verifier fit together:

```sh
cd /tmp/frontier-harness-lite
/tmp/harbor-venv/bin/harbor run \
  -p frontier-harness-eval-lite/fix-code-vulnerability \
  -a oracle \
  --job-name oracle-fix-vuln \
  -o /tmp/harbor-jobs
```

Read `/tmp/harbor-jobs/oracle-fix-vuln/result.json` and the trial's `verifier/` artifacts. A reward of `1.0` means the task and infrastructure are coherent. Oracle validation is not an ompig-slim result.

## Build the container binary

Arena images are amd64, even when the host is ARM64:

```sh
make build-arena-agent
file bin/ompig-slim-linux-amd64
```

The target uses `CGO_ENABLED=0`, so the uploaded binary is static and does not depend on the task image's libc. For Harbor datasets that build host-architecture images on an ARM64 machine, build the matching static binary explicitly:

```sh
make build-arena-agent ARENA_GOARCH=arm64
file bin/ompig-slim-linux-arm64
```

The adapter reads the uploaded ELF architecture and compares it with `uname -m` inside the task container. A mismatch fails setup before the measured run. This guard exists because an emulated parent process can otherwise start successfully while its shell subprocesses are architecture-incompatible.

## Run ompig-slim on one Arena task

Put the repository root on `PYTHONPATH` so Harbor can import the adapter. Use a provider/model pair that ompig-slim can resolve inside the container and that does not depend on host-only OAuth state. For example, with an OpenAI-compatible key:

```sh
cd /tmp/frontier-harness-lite
OPENAI_API_KEY=... PYTHONPATH=/path/to/ompig-slim \
/tmp/harbor-venv/bin/harbor run \
  -p frontier-harness-eval-lite/fix-code-vulnerability \
  -a benchmarks.arena.ompig_harbor_agent:OmpigSlimAgent \
  -m openai/<model-id> \
  --ak binary_path=/path/to/ompig-slim/bin/ompig-slim-linux-amd64 \
  --job-name ompig-arena-smoke \
  -o /tmp/harbor-jobs
```

For an OpenAI-compatible endpoint or gateway, add:

```sh
  --base-url https://endpoint.example/v1 \
  --api-format openai_chat_completions
```

The adapter writes a temporary custom provider entry inside the isolated container profile. It does not modify the host profile. `context_window` and `max_output_tokens` can be overridden with `--ak` when the endpoint needs exact values.

For Devin, export a direct Devin API credential as `DEVIN_API_KEY` and select it explicitly:

```sh
cd /tmp/frontier-harness-lite
DEVIN_API_KEY=... PYTHONPATH=/path/to/ompig-slim \
/tmp/harbor-venv/bin/harbor run \
  -p frontier-harness-eval-lite/fix-code-vulnerability \
  -a benchmarks.arena.ompig_harbor_agent:OmpigSlimAgent \
  -m devin/swe-2-1 \
  --api-key-name DEVIN_API_KEY \
  --ak binary_path=/path/to/ompig-slim/bin/ompig-slim-linux-amd64 \
  --job-name ompig-devin-fix-vuln \
  -o /tmp/harbor-jobs
```

The adapter writes a container-local `devin` provider entry using the `devin-agent` transport. For `swe-2-1` it records a 262,144-token context window and 65,536 output tokens, matching the host-discovered model metadata. Devin usage currently reports zero prices in this configuration, so Harbor's `cost_usd` is not evidence that provider usage was free; use token counts as the efficiency signal.

Like other Harbor agents, this injects the credential into the task container's agent execution environment. Run it only on tasks and machines whose container contents you trust, never commit the value, and inspect artifacts before sharing them. Harbor redacts sensitive environment values in its persisted configuration and scrubs exact matches from trial artifacts, but the model and task code can still observe the environment inside the container. This is the standard Harbor credential boundary, not a secret-safe sandbox.

The adapter deliberately does not copy `~/.pi`, `~/.config`, broker state, stored OAuth accounts, or profile databases into the container. Pass explicit environment credentials instead. A host login to Devin or another OAuth provider is not automatically available inside Arena containers.

Harbor writes:

```text
/tmp/harbor-jobs/<job>/result.json
/tmp/harbor-jobs/<job>/<trial>/agent/ompig-events.jsonl
/tmp/harbor-jobs/<job>/<trial>/agent/ompig-stderr.log
/tmp/harbor-jobs/<job>/<trial>/verifier/
```

Inspect artifacts before sharing them. They can contain model output and task-file contents, although the adapter never writes credential values into `models.json`.

## Local validation evidence

Validated on 2026-11-30 with Harbor 0.27.0 on an ARM64 Linux host using QEMU amd64 emulation. Local artifacts were copied to the ignored `benchmark-results/arena/` directory; they are evidence for inspection, not committed test fixtures.

| Run | Artifact | Result | Meaning |
|---|---|---|---|
| oracle `fix-code-vulnerability` | `benchmark-results/arena/oracle-fix-vuln/` | reward 1.0 | task and infrastructure coherent |
| oracle `kv-store-grpc` | `benchmark-results/arena/oracle-kv-store/` | reward 1.0 | second task and infrastructure coherent |
| oracle `fix-git` | `benchmark-results/arena/oracle-fix-git/` | oracle action completed; verifier crashed in `uvx` under QEMU | platform limitation, not an ompig-slim failure |
| deterministic fixture `fix-code-vulnerability` | `benchmark-results/arena/ompig-final-fixture-vuln/` | reward 1.0 | adapter plumbing only; not a model result |
| Devin `swe-2-1` `fix-code-vulnerability` | `benchmark-results/arena/ompig-devin-fix-vuln-modelcfg/` | reward 1.0, 1/1 trials | first real local ompig-slim Arena trial |

The real Devin run finished in 2m42s total under emulation: 1m44s agent execution and about 44s verification. It used 80,763 whole-prompt input tokens by Harbor/Pi accounting (including 22,528 cache-read tokens), 1,622 output tokens, and 0 cache-write tokens across 11 assistant turns. Harbor reported `cost_usd: 0.0` because the Devin model metadata used in the container has zero prices; treat cost as unavailable rather than free. The run's `agent/ompig-stderr.log` is empty, the final event stream completed normally, and a literal scan of the copied artifacts found no occurrence of the credential value.

This is a one-task local validation result. It is not an Arena leaderboard score, not four attempts per task, not the 25-task lite set, and not eligible for official submission because the official path requires Runta execution.

## Next decision

Choose whether FrontierHarness Arena should remain a local validation harness or become an official submission effort. Official participation needs a Runta evaluation on suitable x86-64 infrastructure, an explicitly approved portable provider credential, and a decision about who pays for or sponsors the full 25-task, four-attempt evaluation. The local ARM64+QEMU result proves the ompig-slim adapter and one real task execution, but it does not answer that submission question.

## Deterministic adapter fixture

`benchmarks/arena/fixture_server.py` is an OpenAI-compatible fixture that emits one shell command read from `/tmp/arena-fixture-command.txt`, then stops. It exists to prove the adapter's upload, inference transport, tool-call execution, event accounting, and verifier plumbing without provider quota. It is not a model, does not measure capability, and must never be used for a reported benchmark result.

Run the unit-level adapter checks with:

```sh
make test-arena-adapter
```

A container-level fixture run can be produced by writing one harmless command to a temporary file and passing it explicitly:

```sh
printf 'echo adapter-fixture-ok >/tmp/adapter-fixture-ok\n' >/tmp/arena-command.txt
cd /tmp/frontier-harness-lite
OPENAI_API_KEY=fixture PYTHONPATH=/path/to/ompig-slim \
/tmp/harbor-venv/bin/harbor run \
  -p frontier-harness-eval-lite/fix-code-vulnerability \
  -a benchmarks.arena.ompig_harbor_agent:OmpigSlimAgent \
  -m openai/fixture \
  --base-url http://127.0.0.1:18081/v1 \
  --api-format openai_chat_completions \
  --ak binary_path=/path/to/ompig-slim/bin/ompig-slim-linux-amd64 \
  --ak smoke_fixture_command_path=/tmp/arena-command.txt \
  -o /tmp/harbor-jobs
```

The verifier normally fails because the harmless fixture command does not solve the task. The expected evidence is a completed agent run, one bash tool execution in `ompig-events.jsonl`, and token totals in Harbor's `result.json`. A passing verifier under this fixture proves plumbing only if the command happened to solve the task; it is still not a benchmark score.

## Arena scoring differences

Arena's public rules differ from the local harness suite:

- timeouts are still graded and keep the verifier's result;
- infrastructure errors are excluded;
- reward hacking is counted as failure;
- pass rate is verifier passes divided by scored attempts;
- cost uses reported tokens times list prices.

Do not compare Arena pass rates directly with `docs/harness-bench.md` strict passes. The local suite requires a completed terminal outcome and exact weighted artifacts; Arena grades whatever final container state the verifier sees.
