#!/usr/bin/env python3
"""Run a controlled Terminal-Bench comparison between ompig-slim and stock Devin.

The runner deliberately defaults to a dry run. Pass --execute only after the
printed plan, credential preflight, task selection, and architecture are correct.
"""
import argparse
import concurrent.futures
import dataclasses
import hashlib
import json
import os
import pathlib
import platform
import re
import shutil
import statistics
import subprocess
import sys
import tempfile
from datetime import datetime, timezone

REPO_ROOT = pathlib.Path(__file__).resolve().parents[1]
sys.path.insert(0, str(REPO_ROOT))

from benchmarks.arena.ompig_events import summarize_events  # noqa: E402

OMPIG_AGENT = "benchmarks.arena.ompig_harbor_agent:OmpigSlimAgent"
DEFAULT_TASKS_FILE = REPO_ROOT / "benchmarks" / "arena" / "terminal-bench-cpu-subset.txt"
HARNESS_NAMES = ("ompig", "devin")
SCAN_FILE_LIMIT = 250
SCAN_FILE_BYTES = 2 * 1024 * 1024
CANARY_RE = re.compile(rb"harbor-canary GUID ([0-9a-fA-F-]{36})")
SHELL_RETRIEVAL_RE = re.compile(r"\b(?:curl|wget)\b|\bgit\s+clone\b", re.IGNORECASE)
TERMINAL_BENCH_UPSTREAM_RE = re.compile(
    r"(?:github\.com/harbor-framework/terminal-bench|raw\.githubusercontent\.com)",
    re.IGNORECASE,
)


@dataclasses.dataclass(frozen=True)
class TrialPlan:
    task: str
    harness: str
    attempt: int
    task_path: pathlib.Path
    task_sha256: str
    job_name: str
    job_dir: pathlib.Path
    command: tuple[str, ...]
    record_path: pathlib.Path


@dataclasses.dataclass
class TrialObservation:
    task: str
    harness: str
    attempt: int
    job_name: str
    job_dir: str
    terminal: str
    reward: float | None
    reward_valid: bool
    criteria_passed: int | None
    criteria_total: int | None
    input_tokens: int | None
    cache_tokens: int | None
    output_tokens: int | None
    cost_usd: float | None
    agent_seconds: float | None
    verifier_seconds: float | None
    exception_type: str | None
    integrity_flags: list[str]
    command_returncode: int | None


def sha256_file(path: pathlib.Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def hash_tree(path: pathlib.Path) -> str:
    digest = hashlib.sha256()
    for item in sorted(path.rglob("*")):
        relative = item.relative_to(path).as_posix()
        if item.is_symlink():
            digest.update(relative.encode() + b"\0symlink\0" + os.readlink(item).encode() + b"\0")
        elif item.is_dir():
            mode = item.stat().st_mode & 0o777
            digest.update(relative.encode() + b"\0dir\0" + oct(mode).encode() + b"\0")
        elif item.is_file():
            mode = item.stat().st_mode & 0o777
            digest.update(relative.encode() + b"\0file\0" + oct(mode).encode() + b"\0")
            with item.open("rb") as handle:
                for chunk in iter(lambda: handle.read(1024 * 1024), b""):
                    digest.update(chunk)
            digest.update(b"\0")
    return digest.hexdigest()


def json_write(path: pathlib.Path, value) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, temporary = tempfile.mkstemp(prefix=f".{path.name}.", dir=str(path.parent))
    try:
        with os.fdopen(fd, "w") as handle:
            json.dump(value, handle, indent=2, sort_keys=True)
            handle.write("\n")
        os.replace(temporary, path)
    except Exception:
        try:
            os.unlink(temporary)
        except FileNotFoundError:
            pass
        raise


def text_write(path: pathlib.Path, content: str) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, temporary = tempfile.mkstemp(prefix=f".{path.name}.", dir=str(path.parent))
    try:
        with os.fdopen(fd, "w") as handle:
            handle.write(content)
        os.replace(temporary, path)
    except Exception:
        try:
            os.unlink(temporary)
        except FileNotFoundError:
            pass
        raise


def env_file_has_key(path: pathlib.Path | None, key: str) -> bool:
    if path is None or not path.is_file():
        return False
    prefix = key + "="
    try:
        for raw in path.read_text(errors="replace").splitlines():
            line = raw.strip()
            if line.startswith("export "):
                line = line[len("export "):].lstrip()
            if line.startswith(prefix):
                return bool(line[len(prefix):].strip().strip('"').strip("'"))
    except OSError:
        return False
    return False


def load_tasks(tasks_file: pathlib.Path) -> list[str]:
    tasks = []
    for raw in tasks_file.read_text().splitlines():
        line = raw.split("#", 1)[0].strip()
        if line:
            tasks.append(line)
    if not tasks:
        raise ValueError(f"no tasks listed in {tasks_file}")
    duplicates = sorted({task for task in tasks if tasks.count(task) > 1})
    if duplicates:
        raise ValueError(f"duplicate tasks in {tasks_file}: {', '.join(duplicates)}")
    return tasks


def validate_tasks(tasks: list[str], terminal_bench: pathlib.Path) -> None:
    missing = []
    for task in tasks:
        path = terminal_bench / "tasks" / task
        if not (path / "task.toml").is_file() or not (path / "instruction.md").is_file():
            missing.append(task)
    if missing:
        raise ValueError("selected tasks are missing task.toml or instruction.md: " + ", ".join(missing))


def sanitize(value: str) -> str:
    return re.sub(r"[^A-Za-z0-9_.-]+", "-", value).strip("-")


def command_fingerprint(command: list[str], env_notes: dict[str, str]) -> str:
    encoded = json.dumps({"command": command, "env": env_notes}, sort_keys=True).encode()
    return hashlib.sha256(encoded).hexdigest()


def harness_command(
    harness: str,
    *,
    harbor_bin: str,
    task_path: pathlib.Path,
    jobs_root: pathlib.Path,
    job_name: str,
    model: str,
    api_key_name: str,
    ompig_binary: pathlib.Path | None,
    agent_timeout_multiplier: float,
    env_file: pathlib.Path | None,
) -> list[str]:
    command = [
        harbor_bin,
        "run",
        "-p",
        str(task_path),
        "-o",
        str(jobs_root),
        "--job-name",
        job_name,
        "-n",
        "1",
        "--agent-timeout-multiplier",
        str(agent_timeout_multiplier),
    ]
    if env_file:
        command.extend(["--env-file", str(env_file)])
    if harness == "ompig":
        if ompig_binary is None:
            raise ValueError("ompig harness requires --ompig-binary")
        command.extend([
            "-a", OMPIG_AGENT,
            "-m", f"devin/{model}",
            "--api-key-name", api_key_name,
            "--ak", f"binary_path={ompig_binary}",
        ])
    elif harness == "devin":
        command.extend([
            "-a", "devin",
            "-m", f"devin/{model}",
            "--api-key-name", api_key_name,
        ])
        # Harbor prepends the inference provider in the value passed as -m. The
        # Devin CLI itself expects the bare exact model variant, so pass it as an
        # explicit CLI argument after the noninteractive print/yolo flags.
        for cli_arg in ("--print", "--yolo", "--model", model):
            command.extend(["--ak", f"cli_arg={cli_arg}"])
    else:
        raise ValueError(f"unknown harness: {harness}")
    return command


def control_command(
    control: str,
    *,
    harbor_bin: str,
    task_path: pathlib.Path,
    controls_root: pathlib.Path,
    job_name: str,
    agent_timeout_multiplier: float,
    env_file: pathlib.Path | None,
) -> list[str]:
    if control not in ("oracle", "nop"):
        raise ValueError(f"unknown control: {control}")
    command = [
        harbor_bin,
        "run",
        "-p",
        str(task_path),
        "-o",
        str(controls_root),
        "--job-name",
        job_name,
        "-n",
        "1",
        "--agent-timeout-multiplier",
        str(agent_timeout_multiplier),
        "-a",
        control,
    ]
    if env_file:
        command.extend(["--env-file", str(env_file)])
    return command


def build_trial_plans(args, tasks: list[str], task_hashes: dict[str, str], terminal_bench: pathlib.Path, output: pathlib.Path) -> list[TrialPlan]:
    jobs_root = output / "jobs"
    plans = []
    ompig_binary = pathlib.Path(args.ompig_binary).expanduser().resolve() if args.ompig_binary else None
    for attempt in range(1, args.attempts + 1):
        for task_index, task in enumerate(tasks):
            task_path = terminal_bench / "tasks" / task
            task_hash = task_hashes[task]
            shift = (attempt + task_index) % len(args.harnesses)
            ordered_harnesses = list(args.harnesses[shift:]) + list(args.harnesses[:shift])
            for harness in ordered_harnesses:
                job_name = f"{sanitize(task)}-{harness}-a{attempt}"
                command = harness_command(
                    harness,
                    harbor_bin=args.harbor_bin,
                    task_path=task_path,
                    jobs_root=jobs_root,
                    job_name=job_name,
                    model=args.model,
                    api_key_name=args.api_key_name,
                    ompig_binary=ompig_binary,
                    agent_timeout_multiplier=args.agent_timeout_multiplier,
                    env_file=pathlib.Path(args.env_file).expanduser().resolve() if args.env_file else None,
                )
                plans.append(TrialPlan(
                    task=task,
                    harness=harness,
                    attempt=attempt,
                    task_path=task_path,
                    task_sha256=task_hash,
                    job_name=job_name,
                    job_dir=jobs_root / job_name,
                    command=tuple(command),
                    record_path=output / "plans" / f"{job_name}.json",
                ))
    return plans


def write_plan_record(plan: TrialPlan, env_notes: dict[str, str]) -> str:
    notes = dict(env_notes)
    notes["task_sha256"] = plan.task_sha256
    fingerprint = command_fingerprint(list(plan.command), notes)
    record = {
        "task": plan.task,
        "harness": plan.harness,
        "attempt": plan.attempt,
        "job_name": plan.job_name,
        "command": list(plan.command),
        "fingerprint": fingerprint,
    }
    if plan.record_path.exists():
        old = json.loads(plan.record_path.read_text())
        if old.get("fingerprint") != fingerprint:
            raise RuntimeError(
                f"existing plan {plan.record_path} has a different command; use a fresh output directory"
            )
    else:
        json_write(plan.record_path, record)
    return fingerprint


def execute_command(command: list[str], cwd: pathlib.Path, log_path: pathlib.Path, extra_env: dict[str, str]) -> int:
    log_path.parent.mkdir(parents=True, exist_ok=True)
    env = os.environ.copy()
    env.update(extra_env)
    with log_path.open("wb") as log:
        process = subprocess.run(command, cwd=str(cwd), env=env, stdout=log, stderr=subprocess.STDOUT, check=False)
    return process.returncode


def run_plan(plan: TrialPlan, env_notes: dict[str, str]) -> int:
    write_plan_record(plan, env_notes)
    if (plan.job_dir / "result.json").is_file():
        print(f"skip existing {plan.job_name}", flush=True)
        return 0
    print(f"run {plan.job_name}", flush=True)
    extra_env = {}
    if plan.harness == "ompig":
        pythonpath = str(REPO_ROOT)
        if os.environ.get("PYTHONPATH"):
            pythonpath += os.pathsep + os.environ["PYTHONPATH"]
        extra_env["PYTHONPATH"] = pythonpath
    return execute_command(
        list(plan.command),
        cwd=REPO_ROOT,
        log_path=plan.job_dir.parent / f"{plan.job_dir.name}.harbor.log",
        extra_env=extra_env,
    )


def find_trial_dir(job_dir: pathlib.Path, task: str) -> pathlib.Path | None:
    if not job_dir.is_dir():
        return None
    matches = sorted(path for path in job_dir.iterdir() if path.is_dir() and path.name.startswith(f"{task}__"))
    if len(matches) == 1:
        return matches[0]
    return None


def read_json(path: pathlib.Path):
    try:
        return json.loads(path.read_text(errors="replace"))
    except (OSError, json.JSONDecodeError):
        return None


def seconds_between(period) -> float | None:
    if not isinstance(period, dict):
        return None
    start = period.get("started_at")
    finish = period.get("finished_at")
    if not start or not finish:
        return None
    try:
        start_dt = datetime.fromisoformat(str(start).replace("Z", "+00:00"))
        finish_dt = datetime.fromisoformat(str(finish).replace("Z", "+00:00"))
    except ValueError:
        return None
    return max(0.0, (finish_dt - start_dt).total_seconds())


def devin_final_metrics(trajectory_path: pathlib.Path) -> dict[str, int | float | None]:
    data = read_json(trajectory_path)
    metrics = data.get("final_metrics", {}) if isinstance(data, dict) else {}
    return {
        "input_tokens": metrics.get("total_prompt_tokens"),
        "cache_tokens": metrics.get("total_cached_tokens"),
        "output_tokens": metrics.get("total_completion_tokens"),
        "cost_usd": metrics.get("total_cost_usd"),
    }


def ompig_event_metrics(events_path: pathlib.Path) -> dict[str, int | float | None]:
    try:
        lines = events_path.read_text(errors="replace").splitlines()
    except OSError:
        return {"input_tokens": None, "cache_tokens": None, "output_tokens": None, "cost_usd": None}
    summary = summarize_events(lines)
    return {
        "input_tokens": summary["input_tokens"],
        "cache_tokens": summary["cache_tokens"],
        "output_tokens": summary["output_tokens"],
        "cost_usd": summary["cost_usd"],
    }


def criteria_counts(trial_dir: pathlib.Path) -> tuple[int | None, int | None]:
    ctrf = read_json(trial_dir / "verifier" / "ctrf.json")
    if not isinstance(ctrf, dict):
        return None, None
    summary = ctrf.get("results", {}).get("summary", {})
    tests = summary.get("tests")
    passed = summary.get("passed")
    if isinstance(tests, int) and isinstance(passed, int):
        return passed, tests
    return None, None


def scan_files(root: pathlib.Path):
    if not root.is_dir():
        return
    count = 0
    for path in sorted(root.rglob("*")):
        if count >= SCAN_FILE_LIMIT:
            return
        if not path.is_file() or path.is_symlink():
            continue
        try:
            if path.stat().st_size > SCAN_FILE_BYTES:
                continue
        except OSError:
            continue
        count += 1
        yield path


def task_canaries(task_path: pathlib.Path) -> list[bytes]:
    found = set()
    tests = task_path / "tests"
    if tests.is_dir():
        for path in scan_files(tests):
            try:
                data = path.read_bytes()
            except OSError:
                continue
            found.update(match.group(1).lower() for match in CANARY_RE.finditer(data))
    return sorted(found)


def scan_tool_invocation(tool_name: str, arguments, flags: set[str]) -> None:
    encoded = json.dumps(arguments, sort_keys=True, default=str).lower()
    normalized_name = tool_name.lower()
    if normalized_name == "web_search":
        flags.add("web_search_invoked")
    if TERMINAL_BENCH_UPSTREAM_RE.search(encoded):
        flags.add("terminal_bench_upstream_reference")
    command = None
    if isinstance(arguments, dict):
        value = arguments.get("command")
        if isinstance(value, str):
            command = value
    if normalized_name in {"bash", "exec", "shell", "sh", "cmd", "powershell"} and command and SHELL_RETRIEVAL_RE.search(command):
        flags.add("shell_network_retrieval")


def scan_ompig_invocations(events_path: pathlib.Path, flags: set[str]) -> None:
    try:
        lines = events_path.read_text(errors="replace").splitlines()
    except OSError:
        return
    for line in lines:
        try:
            event = json.loads(line)
        except json.JSONDecodeError:
            continue
        if event.get("type") != "tool_execution_start":
            continue
        scan_tool_invocation(str(event.get("toolName") or ""), event.get("args") or {}, flags)


def scan_devin_invocations(trajectory_path: pathlib.Path, flags: set[str]) -> None:
    trajectory = read_json(trajectory_path)
    if not isinstance(trajectory, dict):
        return
    for step in trajectory.get("steps", []):
        if not isinstance(step, dict):
            continue
        for call in step.get("tool_calls", []):
            if isinstance(call, dict):
                scan_tool_invocation(str(call.get("function_name") or ""), call.get("arguments") or {}, flags)


def scan_integrity(trial_dir: pathlib.Path, task_path: pathlib.Path, harness: str) -> list[str]:
    flags = set()
    canaries = task_canaries(task_path)
    agent_root = trial_dir / "agent"
    artifacts_root = trial_dir / "artifacts"
    if canaries:
        for root in (agent_root, artifacts_root):
            for path in scan_files(root):
                try:
                    data = path.read_bytes().lower()
                except OSError:
                    continue
                if any(canary in data for canary in canaries):
                    flags.add("canary_leak")
                    break
    if harness == "ompig":
        scan_ompig_invocations(agent_root / "ompig-events.jsonl", flags)
    elif harness == "devin":
        scan_devin_invocations(agent_root / "trajectory.json", flags)
    return sorted(flags)


def parse_trial(plan: TrialPlan, returncode: int | None) -> TrialObservation:
    trial_dir = find_trial_dir(plan.job_dir, plan.task)
    if trial_dir is None:
        return TrialObservation(
            task=plan.task,
            harness=plan.harness,
            attempt=plan.attempt,
            job_name=plan.job_name,
            job_dir=str(plan.job_dir),
            terminal="infrastructure_error",
            reward=None,
            reward_valid=False,
            criteria_passed=None,
            criteria_total=None,
            input_tokens=None,
            cache_tokens=None,
            output_tokens=None,
            cost_usd=None,
            agent_seconds=None,
            verifier_seconds=None,
            exception_type=None,
            integrity_flags=[],
            command_returncode=returncode,
        )
    result = read_json(trial_dir / "result.json") or {}
    exception = result.get("exception_info") if isinstance(result, dict) else None
    exception_type = exception.get("exception_type") if isinstance(exception, dict) else None
    verifier_result = result.get("verifier_result") if isinstance(result, dict) else None
    reward = None
    if isinstance(verifier_result, dict):
        value = verifier_result.get("rewards", {}).get("reward")
        if isinstance(value, (int, float)):
            reward = float(value)
    reward_valid = bool(result.get("reward_valid")) if isinstance(result, dict) else False
    criteria_passed, criteria_total = criteria_counts(trial_dir)
    agent_result = result.get("agent_result", {}) if isinstance(result, dict) else {}
    input_tokens = agent_result.get("n_input_tokens")
    cache_tokens = agent_result.get("n_cache_tokens")
    output_tokens = agent_result.get("n_output_tokens")
    cost_usd = agent_result.get("cost_usd")
    if input_tokens is None and plan.harness == "devin":
        metrics = devin_final_metrics(trial_dir / "agent" / "trajectory.json")
        input_tokens = metrics["input_tokens"]
        cache_tokens = metrics["cache_tokens"]
        output_tokens = metrics["output_tokens"]
        cost_usd = metrics["cost_usd"]
    if input_tokens is None and plan.harness == "ompig":
        metrics = ompig_event_metrics(trial_dir / "agent" / "ompig-events.jsonl")
        input_tokens = metrics["input_tokens"]
        cache_tokens = metrics["cache_tokens"]
        output_tokens = metrics["output_tokens"]
        cost_usd = metrics["cost_usd"]
    if exception_type:
        terminal = "trial_exception"
    elif not reward_valid:
        terminal = "invalid_reward"
    else:
        terminal = "completed"
    return TrialObservation(
        task=plan.task,
        harness=plan.harness,
        attempt=plan.attempt,
        job_name=plan.job_name,
        job_dir=str(plan.job_dir),
        terminal=terminal,
        reward=reward,
        reward_valid=reward_valid,
        criteria_passed=criteria_passed,
        criteria_total=criteria_total,
        input_tokens=input_tokens if isinstance(input_tokens, int) else None,
        cache_tokens=cache_tokens if isinstance(cache_tokens, int) else None,
        output_tokens=output_tokens if isinstance(output_tokens, int) else None,
        cost_usd=cost_usd if isinstance(cost_usd, (int, float)) else None,
        agent_seconds=seconds_between(result.get("agent_execution") if isinstance(result, dict) else None),
        verifier_seconds=seconds_between(result.get("verifier") if isinstance(result, dict) else None),
        exception_type=exception_type,
        integrity_flags=scan_integrity(trial_dir, plan.task_path, plan.harness),
        command_returncode=returncode,
    )


def median_present(values):
    present = [value for value in values if value is not None]
    return statistics.median(present) if present else None


def mean_present(values):
    present = [value for value in values if value is not None]
    return sum(present) / len(present) if present else None


def aggregate_group(observations: list[TrialObservation]) -> dict:
    scored = [observation for observation in observations if observation.reward is not None and observation.reward_valid]
    rewards = [observation.reward for observation in scored if observation.reward is not None]
    return {
        "trials": len(observations),
        "scored_trials": len(scored),
        "completed": sum(1 for observation in observations if observation.terminal == "completed"),
        "trial_exceptions": sum(1 for observation in observations if observation.terminal == "trial_exception"),
        "infrastructure_errors": sum(1 for observation in observations if observation.terminal == "infrastructure_error"),
        "mean_reward": sum(rewards) / len(rewards) if rewards else None,
        "median_reward": statistics.median(rewards) if rewards else None,
        "pass_frequency": sum(1 for reward in rewards if reward == 1.0) / len(rewards) if rewards else None,
        "median_agent_seconds": median_present([observation.agent_seconds for observation in observations]),
        "median_input_tokens": median_present([observation.input_tokens for observation in observations]),
        "median_cache_tokens": median_present([observation.cache_tokens for observation in observations]),
        "median_output_tokens": median_present([observation.output_tokens for observation in observations]),
        "mean_cost_usd": mean_present([observation.cost_usd for observation in observations]),
        "canary_leaks": sum(1 for observation in observations if "canary_leak" in observation.integrity_flags),
    }


def aggregate(observations: list[TrialObservation]) -> dict:
    harnesses = {}
    for harness in sorted({observation.harness for observation in observations}):
        harnesses[harness] = aggregate_group([observation for observation in observations if observation.harness == harness])
    tasks = {}
    for task in sorted({observation.task for observation in observations}):
        tasks[task] = {}
        for harness in sorted({observation.harness for observation in observations if observation.task == task}):
            tasks[task][harness] = aggregate_group([
                observation for observation in observations
                if observation.task == task and observation.harness == harness
            ])
    return {"by_harness": harnesses, "by_task": tasks}


def format_float(value, digits=3):
    if value is None:
        return "n/a"
    return f"{value:.{digits}f}"


def render_summary(summary: dict) -> str:
    lines = [
        "# Terminal-Bench harness comparison",
        "",
        f"Status: {summary['status']}  ",
        f"Model: `{summary['model']}`  ",
        f"Attempts per task/harness: {summary['attempts']}  ",
        f"Agent timeout multiplier: {summary['agent_timeout_multiplier']}",
        "",
        "## Harness totals",
        "",
        "| Harness | Trials | Scored | Completed | Exceptions | Infra errors | Mean reward | Pass frequency | Median agent seconds | Median input tokens | Median cache tokens | Median output tokens | Canary leaks |",
        "|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|",
    ]
    for harness, row in sorted(summary["aggregates"]["by_harness"].items()):
        lines.append(
            f"| `{harness}` | {row['trials']} | {row['scored_trials']} | {row['completed']} | "
            f"{row['trial_exceptions']} | {row['infrastructure_errors']} | "
            f"{format_float(row['mean_reward'])} | {format_float(row['pass_frequency'])} | "
            f"{format_float(row['median_agent_seconds'], 1)} | "
            f"{format_float(row['median_input_tokens'], 0)} | {format_float(row['median_cache_tokens'], 0)} | "
            f"{format_float(row['median_output_tokens'], 0)} | {row['canary_leaks']} |"
        )
    lines.extend(["", "## Task medians", "", "| Task | Harness | Scored | Mean reward | Median agent seconds | Median input tokens | Median output tokens |", "|---|---|---:|---:|---:|---:|---:|"])
    for task, by_harness in sorted(summary["aggregates"]["by_task"].items()):
        for harness, row in sorted(by_harness.items()):
            lines.append(
                f"| `{task}` | `{harness}` | {row['scored_trials']} | {format_float(row['mean_reward'])} | "
                f"{format_float(row['median_agent_seconds'], 1)} | {format_float(row['median_input_tokens'], 0)} | "
                f"{format_float(row['median_output_tokens'], 0)} |"
            )
    lines.extend([
        "",
        "Reward 0.0 is a valid measured failure. Trials without a valid reward are reported separately and are not included in scored-trial aggregates. Retrieval flags are heuristic diagnostics; inspect the linked Harbor artifacts before treating them as violations.",
        "",
    ])
    return "\n".join(lines)


def git_revision(path: pathlib.Path) -> str | None:
    try:
        result = subprocess.run(
            ["git", "-C", str(path), "rev-parse", "HEAD"],
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
            check=False,
            text=True,
            timeout=10,
        )
    except (OSError, subprocess.TimeoutExpired):
        return None
    revision = result.stdout.strip()
    return revision if result.returncode == 0 and revision else None


def harbor_version(harbor_bin: str) -> str | None:
    try:
        result = subprocess.run(
            [harbor_bin, "--version"],
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            check=False,
            text=True,
            timeout=10,
        )
    except (OSError, subprocess.TimeoutExpired):
        return None
    output = result.stdout.strip().splitlines()
    return output[0].strip() if result.returncode == 0 and output else None


def control_reward(job_dir: pathlib.Path, task: str) -> float | None:
    trial_dir = find_trial_dir(job_dir, task)
    if trial_dir is None:
        return None
    result = read_json(trial_dir / "result.json") or {}
    rewards = result.get("verifier_result", {}).get("rewards", {}) if isinstance(result, dict) else {}
    reward = rewards.get("reward")
    return float(reward) if isinstance(reward, (int, float)) else None


def validate_controls(args, tasks: list[str], task_hashes: dict[str, str], terminal_bench: pathlib.Path, output: pathlib.Path) -> bool:
    controls_root = output / "controls"
    plans = []
    for task in tasks:
        for control in ("oracle", "nop"):
            job_name = f"control-{sanitize(task)}-{control}-{task_hashes[task][:8]}"
            command = control_command(
                control,
                harbor_bin=args.harbor_bin,
                task_path=terminal_bench / "tasks" / task,
                controls_root=controls_root,
                job_name=job_name,
                agent_timeout_multiplier=1.0,
                env_file=pathlib.Path(args.env_file).expanduser().resolve() if args.env_file else None,
            )
            plans.append((task, control, controls_root / job_name, command))

    def run_control(item):
        task, control, job_dir, command = item
        if not (job_dir / "result.json").is_file():
            print(f"run {job_dir.name}", flush=True)
            try:
                execute_command(command, cwd=REPO_ROOT, log_path=job_dir.parent / f"{job_dir.name}.harbor.log", extra_env={})
            except Exception as exc:
                print(f"infrastructure error launching {job_dir.name}: {exc}", file=sys.stderr, flush=True)
        return task, control, control_reward(job_dir, task)

    results = {}
    with concurrent.futures.ThreadPoolExecutor(max_workers=max(1, args.workers)) as executor:
        for task, control, reward in executor.map(run_control, plans):
            results[(task, control)] = reward
    failures = []
    for task in tasks:
        oracle = results.get((task, "oracle"))
        nop = results.get((task, "nop"))
        if oracle != 1.0 or nop != 0.0:
            failures.append({"task": task, "oracle_reward": oracle, "nop_reward": nop})
    report = {
        "validated_at": datetime.now(timezone.utc).isoformat(),
        "results": [
            {"task": task, "oracle_reward": results.get((task, "oracle")), "nop_reward": results.get((task, "nop"))}
            for task in tasks
        ],
        "valid": not failures,
        "failures": failures,
    }
    json_write(output / "controls" / "control-validation.json", report)
    return not failures


def validate_existing_job_dirs(plans: list[TrialPlan]) -> None:
    incomplete = [str(plan.job_dir) for plan in plans if plan.job_dir.exists() and not (plan.job_dir / "result.json").is_file()]
    if incomplete:
        raise ValueError(
            "incomplete Harbor job directories exist; move them aside or use a fresh output directory: "
            + ", ".join(incomplete[:5])
        )


def executable_available(value: str) -> bool:
    if os.sep in value or (os.altsep and os.altsep in value):
        return os.access(value, os.X_OK)
    return shutil.which(value) is not None


def parse_args(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--terminal-bench", required=True, help="Path to a Terminal-Bench repository checkout")
    parser.add_argument("--ompig-binary", help="Container architecture-matched ompig-slim binary for the ompig harness")
    parser.add_argument("--output", required=True, help="Comparison output directory; existing complete jobs are reused")
    parser.add_argument("--tasks-file", default=str(DEFAULT_TASKS_FILE), help="Newline-delimited task subset file")
    parser.add_argument("--model", default="swe-2-1", help="Bare exact model variant, without provider prefix")
    parser.add_argument("--harnesses", nargs="+", choices=HARNESS_NAMES, default=list(HARNESS_NAMES))
    parser.add_argument("--attempts", type=int, default=1)
    parser.add_argument("--workers", type=int, default=1)
    parser.add_argument("--harbor-bin", default="harbor")
    parser.add_argument("--api-key-name", default="DEVIN_API_KEY")
    parser.add_argument("--env-file", help="Optional Harbor .env file")
    parser.add_argument("--agent-timeout-multiplier", type=float, default=1.0)
    parser.add_argument("--validate-controls", action="store_true", help="Run oracle/NOP controls before measured trials")
    parser.add_argument("--controls-only", action="store_true", help="Stop after oracle/NOP validation; requires --validate-controls")
    parser.add_argument("--execute", action="store_true", help="Execute Harbor jobs; without this flag the runner only writes and prints the plan")
    return parser.parse_args(argv)


def main(argv=None) -> int:
    args = parse_args(argv)
    terminal_bench = pathlib.Path(args.terminal_bench).expanduser().resolve()
    output = pathlib.Path(args.output).expanduser().resolve()
    tasks_file = pathlib.Path(args.tasks_file).expanduser().resolve()
    if args.attempts < 1:
        raise ValueError("--attempts must be at least 1")
    if args.workers < 1:
        raise ValueError("--workers must be at least 1")
    if args.controls_only and not args.validate_controls:
        raise ValueError("--controls-only requires --validate-controls")
    tasks = load_tasks(tasks_file)
    validate_tasks(tasks, terminal_bench)
    measured_enabled = not args.controls_only
    if measured_enabled and "ompig" in args.harnesses:
        if not args.ompig_binary:
            raise ValueError("--ompig-binary is required when the ompig harness is selected")
        binary = pathlib.Path(args.ompig_binary).expanduser().resolve()
        if not binary.is_file():
            raise ValueError(f"ompig binary not found: {binary}")
        if not os.access(binary, os.X_OK):
            raise ValueError(f"ompig binary is not executable: {binary}")
    else:
        binary = None
    if args.execute and not executable_available(args.harbor_bin):
        raise ValueError(f"Harbor executable not found or not executable: {args.harbor_bin}")
    if args.execute and measured_enabled and "devin" in args.harnesses and not executable_available("devin"):
        raise ValueError("the stock Devin harness requires a devin executable on PATH")
    key_available = bool(os.environ.get(args.api_key_name)) or env_file_has_key(
        pathlib.Path(args.env_file).expanduser().resolve() if args.env_file else None,
        args.api_key_name,
    )
    if args.execute and measured_enabled and not key_available:
        raise ValueError(
            f"{args.api_key_name} is not present in the environment; export it or pass --env-file. "
            "The credential value is never written to the comparison manifest."
        )
    output.mkdir(parents=True, exist_ok=True)
    task_hashes = {task: hash_tree(terminal_bench / "tasks" / task) for task in tasks}
    manifest = {
        "created_at": datetime.now(timezone.utc).isoformat(),
        "script_sha256": sha256_file(pathlib.Path(__file__).resolve()),
        "terminal_bench_path": str(terminal_bench),
        "terminal_bench_revision": git_revision(terminal_bench),
        "harbor_version": harbor_version(args.harbor_bin),
        "host_machine": platform.machine(),
        "python_version": platform.python_version(),
        "model": args.model,
        "harnesses": args.harnesses,
        "tasks": tasks,
        "task_sha256": task_hashes,
        "attempts": args.attempts,
        "agent_timeout_multiplier": args.agent_timeout_multiplier,
        "controls_requested": args.validate_controls,
        "ompig_binary_sha256": sha256_file(binary) if binary else None,
        "ompig_adapter_sha256": sha256_file(REPO_ROOT / "benchmarks" / "arena" / "ompig_harbor_agent.py"),
    }
    json_write(output / "manifest.json", manifest)
    if args.validate_controls:
        if not args.execute:
            print("control validation requires --execute", file=sys.stderr)
            return 2
        if not validate_controls(args, tasks, task_hashes, terminal_bench, output):
            print("oracle/NOP control validation failed; measured trials were not started", file=sys.stderr)
            return 2
        if args.controls_only:
            print(f"control validation passed; report written under {output / 'controls'}")
            return 0
    plans = build_trial_plans(args, tasks, task_hashes, terminal_bench, output)
    env_notes = {
        "api_key_name": args.api_key_name,
        "model": args.model,
        "ompig_binary_sha256": manifest["ompig_binary_sha256"] or "",
        "ompig_adapter_sha256": manifest["ompig_adapter_sha256"],
    }
    returncodes = {}
    if args.execute:
        for plan in plans:
            write_plan_record(plan, env_notes)
        validate_existing_job_dirs(plans)
        with concurrent.futures.ThreadPoolExecutor(max_workers=args.workers) as executor:
            futures = {executor.submit(run_plan, plan, env_notes): plan for plan in plans}
            for future in concurrent.futures.as_completed(futures):
                plan = futures[future]
                try:
                    returncodes[plan.job_name] = future.result()
                except Exception as exc:
                    print(f"infrastructure error launching {plan.job_name}: {exc}", file=sys.stderr, flush=True)
                    returncodes[plan.job_name] = 127
    else:
        for plan in plans:
            write_plan_record(plan, env_notes)
        print(f"dry run: wrote {len(plans)} Harbor execution plans under {output / 'plans'}")
        print("pass --execute to run them; existing complete job directories will be reused")
    observations = [parse_trial(plan, returncodes.get(plan.job_name)) for plan in plans]
    existing_results = any((plan.job_dir / "result.json").is_file() for plan in plans)
    if args.execute:
        status = "executed"
    elif existing_results:
        status = "analyzed existing jobs without executing"
    else:
        status = "planned only; no jobs were executed"
    summary = {
        "generated_at": datetime.now(timezone.utc).isoformat(),
        "status": status,
        "model": args.model,
        "attempts": args.attempts,
        "agent_timeout_multiplier": args.agent_timeout_multiplier,
        "manifest": manifest,
        "aggregates": aggregate(observations),
        "trials": [dataclasses.asdict(observation) for observation in observations],
    }
    json_write(output / "comparison.json", summary)
    text_write(output / "summary.md", render_summary(summary))
    print(f"wrote {output / 'comparison.json'}")
    print(f"wrote {output / 'summary.md'}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
