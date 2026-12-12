#!/usr/bin/env python3
"""Run outcome-based harness evaluations against Pi-compatible or OMP coding CLIs."""
import argparse
import concurrent.futures
import dataclasses
import hashlib
import json
import os
import pathlib
import re
import shutil
import signal
import statistics
import subprocess
import sys
import tempfile
import time

import harness_container
import omp_daemon

PASS_THRESHOLD = 1.0
DIFFICULTIES = ("core", "hard", "frontier")
UNSCORED_TERMINALS = {"infrastructure_error", "provider_quota_error"}
QUOTA_ERROR = re.compile(r"(resource_exhausted|rate limit|usage limit|quota|429)", re.IGNORECASE)


def provider_quota_failure(metrics):
    """Whether the final model failure was provider capacity rather than agent behavior."""
    return (metrics.get("final_stop_reason") == "error"
            and bool(QUOTA_ERROR.search(str(metrics.get("final_error_message") or ""))))


def normalize_terminal(terminal, metrics):
    """Classify a timeout caused by a final provider-quota failure as unscored capacity."""
    if terminal == "timeout" and provider_quota_failure(metrics):
        return "provider_quota_error"
    return terminal


PREFLIGHT_PROMPT = "Reply with the single word ok."
TASK_ID = re.compile(r"^[a-z0-9][a-z0-9-]*$")
BASIC_ENV = (
    "PATH", "LANG", "LC_ALL", "TERM", "TMPDIR", "SystemRoot",
    "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
    "http_proxy", "https_proxy", "all_proxy", "no_proxy",
    "SSL_CERT_FILE", "SSL_CERT_DIR",
)
SECRET_SUFFIXES = ("_API_KEY", "_AUTH_TOKEN", "_OAUTH_TOKEN", "_ACCESS_TOKEN")
PROVIDER_CONFIG_ENV = {
    "AZURE_OPENAI_BASE_URL", "AZURE_OPENAI_RESOURCE_NAME", "AZURE_OPENAI_API_VERSION",
    "AZURE_OPENAI_DEPLOYMENT_NAME_MAP", "GOOGLE_APPLICATION_CREDENTIALS",
    "GOOGLE_CLOUD_PROJECT", "GOOGLE_CLOUD_LOCATION", "GCLOUD_PROJECT",
    "KIMI_CODE_BASE_URL", "OLLAMA_HOST", "ZAI_BIZ_BASE",
}


@dataclasses.dataclass(frozen=True)
class Check:
    type: str
    argv: tuple = ()
    path: str = ""
    keys: tuple = ()
    expected: object = None
    pattern: str = ""
    tools: tuple = ()
    args_regex: str = ""
    output_regex: str = ""
    require_success: bool = False
    timeout: float = 30.0


@dataclasses.dataclass(frozen=True)
class Case:
    name: str
    weight: float
    checks: tuple


@dataclasses.dataclass(frozen=True)
class Task:
    id: str
    family: str
    difficulty: str
    instruction: str
    path: pathlib.Path
    protected: tuple
    cases: tuple
    timeout: float


@dataclasses.dataclass(frozen=True)
class RunConfig:
    binary: pathlib.Path
    model: str
    provider: str
    thinking: str
    user_profile: bool
    base_url: str
    output: pathlib.Path
    timeout_override: float
    cli_flavor: str = "pi-compatible"
    container: object = None


def fail(message):
    raise ValueError(message)


def safe_relative(value, field):
    if not isinstance(value, str) or not value:
        fail(f"{field} must be a non-empty relative path")
    if "\\" in value or re.match(r"^[A-Za-z]:", value):
        fail(f"{field} must use portable forward slashes: {value}")
    path = pathlib.PurePosixPath(value)
    if path.is_absolute() or ".." in path.parts or value.endswith("/") or value == ".":
        fail(f"{field} must stay inside the workspace: {value}")
    return value


def load_check(raw, task_id, case_name, index):
    if not isinstance(raw, dict):
        fail(f"{task_id}/{case_name}: check {index} must be an object")
    kind = raw.get("type")
    if kind == "command":
        argv = raw.get("argv")
        if not isinstance(argv, list) or not argv or not all(isinstance(part, str) and part for part in argv):
            fail(f"{task_id}/{case_name}: command check {index} needs a non-empty argv string list")
        timeout = raw.get("timeout", 30.0)
        if not isinstance(timeout, (int, float)) or timeout <= 0:
            fail(f"{task_id}/{case_name}: command check {index} timeout must be positive")
        return Check(type=kind, argv=tuple(argv), timeout=float(timeout))
    if kind == "json_keys":
        path = safe_relative(raw.get("path"), f"{task_id}/{case_name}: json_keys path")
        keys = raw.get("keys")
        if not isinstance(keys, list) or not keys or not all(isinstance(key, str) and key for key in keys):
            fail(f"{task_id}/{case_name}: json_keys keys must be a non-empty string list")
        if len(keys) != len(set(keys)):
            fail(f"{task_id}/{case_name}: json_keys keys must be unique")
        return Check(type=kind, path=path, keys=tuple(keys))
    if kind in {"json_subset", "json_exact"}:
        path = safe_relative(raw.get("path"), f"{task_id}/{case_name}: {kind} path")
        expected = raw.get("expected")
        if not isinstance(expected, dict):
            fail(f"{task_id}/{case_name}: {kind} expected must be an object")
        return Check(type=kind, path=path, expected=expected)
    if kind == "file_regex":
        path = safe_relative(raw.get("path"), f"{task_id}/{case_name}: file_regex path")
        pattern = raw.get("pattern")
        if not isinstance(pattern, str) or not pattern:
            fail(f"{task_id}/{case_name}: file_regex pattern must be non-empty")
        try:
            re.compile(pattern)
        except re.error as exc:
            fail(f"{task_id}/{case_name}: invalid file_regex pattern: {exc}")
        return Check(type=kind, path=path, pattern=pattern)
    if kind == "file_exists":
        path = safe_relative(raw.get("path"), f"{task_id}/{case_name}: file_exists path")
        return Check(type=kind, path=path)
    if kind == "tool_use":
        tools = raw.get("tools")
        args_regex = raw.get("args_regex", "")
        output_regex = raw.get("output_regex", "")
        require_success = raw.get("require_success", False)
        if not isinstance(tools, list) or not tools or not all(isinstance(tool, str) and tool for tool in tools):
            fail(f"{task_id}/{case_name}: tool_use tools must be a non-empty string list")
        if not isinstance(args_regex, str) or not args_regex:
            fail(f"{task_id}/{case_name}: tool_use args_regex must be non-empty")
        if not isinstance(output_regex, str):
            fail(f"{task_id}/{case_name}: tool_use output_regex must be a string")
        if not isinstance(require_success, bool):
            fail(f"{task_id}/{case_name}: tool_use require_success must be boolean")
        try:
            re.compile(args_regex)
            if output_regex:
                re.compile(output_regex)
        except re.error as exc:
            fail(f"{task_id}/{case_name}: invalid tool_use regex: {exc}")
        return Check(type=kind, tools=tuple(tools), args_regex=args_regex,
                     output_regex=output_regex, require_success=require_success)
    fail(f"{task_id}/{case_name}: unknown check type {kind!r}")


def load_task(directory):
    manifest_path = directory / "task.json"
    try:
        raw = json.loads(manifest_path.read_text())
    except (OSError, json.JSONDecodeError) as exc:
        fail(f"{directory.name}: cannot read task.json: {exc}")
    if not isinstance(raw, dict):
        fail(f"{directory.name}: task.json must contain an object")
    task_id = raw.get("id")
    if not isinstance(task_id, str) or not TASK_ID.fullmatch(task_id) or task_id != directory.name:
        fail(f"{directory.name}: id must match the directory name and use lowercase kebab case")
    family = raw.get("family")
    difficulty = raw.get("difficulty", "core")
    instruction = raw.get("instruction")
    if not isinstance(family, str) or not family:
        fail(f"{task_id}: family must be non-empty")
    if difficulty not in DIFFICULTIES:
        fail(f"{task_id}: difficulty must be one of {', '.join(DIFFICULTIES)}")
    if not isinstance(instruction, str) or not instruction.strip():
        fail(f"{task_id}: instruction must be non-empty")
    timeout = raw.get("timeout_seconds", 240)
    if not isinstance(timeout, (int, float)) or timeout <= 0:
        fail(f"{task_id}: timeout_seconds must be positive")
    for required in ("workspace", "solution"):
        if not (directory / required).is_dir():
            fail(f"{task_id}: missing {required}/ directory")
    for package_part in ("workspace", "solution", "grader"):
        part_path = directory / package_part
        if part_path.is_dir():
            special = workspace_special_nodes(part_path)
            if special:
                fail(f"{task_id}: {package_part}/ contains links or special nodes: {', '.join(special)}")
    protected_raw = raw.get("protected", [])
    if not isinstance(protected_raw, list):
        fail(f"{task_id}: protected must be a list")
    protected = tuple(dict.fromkeys(safe_relative(value, f"{task_id}: protected path") for value in protected_raw))
    for value in protected:
        if not (directory / "workspace" / value).is_file():
            fail(f"{task_id}: protected file missing from workspace: {value}")
    cases_raw = raw.get("cases")
    if not isinstance(cases_raw, list) or not cases_raw:
        fail(f"{task_id}: cases must be a non-empty list")
    cases = []
    names = set()
    total = 0.0
    for case_index, raw_case in enumerate(cases_raw):
        if not isinstance(raw_case, dict):
            fail(f"{task_id}: case {case_index} must be an object")
        name = raw_case.get("name")
        weight = raw_case.get("weight")
        checks_raw = raw_case.get("checks")
        if not isinstance(name, str) or not name or name in names:
            fail(f"{task_id}: case names must be non-empty and unique")
        if not isinstance(weight, (int, float)) or weight <= 0:
            fail(f"{task_id}/{name}: weight must be positive")
        if not isinstance(checks_raw, list) or not checks_raw:
            fail(f"{task_id}/{name}: checks must be a non-empty list")
        checks = tuple(load_check(check, task_id, name, index) for index, check in enumerate(checks_raw))
        for check in checks:
            if check.type == "command":
                for part in check.argv:
                    if part.startswith("grader/") and not (directory / part).is_file():
                        fail(f"{task_id}/{name}: grader file missing: {part}")
        names.add(name)
        total += float(weight)
        cases.append(Case(name=name, weight=float(weight), checks=checks))
    if abs(total - 1.0) > 0.000001:
        fail(f"{task_id}: case weights sum to {total}, not 1.0")
    return Task(id=task_id, family=family, difficulty=difficulty, instruction=instruction.strip(), path=directory,
                protected=protected, cases=tuple(cases), timeout=float(timeout))


def load_tasks(root):
    root = pathlib.Path(root)
    if not root.is_dir():
        fail(f"task root does not exist: {root}")
    tasks = [load_task(path) for path in sorted(root.iterdir()) if path.is_dir()]
    if not tasks:
        fail(f"task root has no task packages: {root}")
    ids = [task.id for task in tasks]
    if len(ids) != len(set(ids)):
        fail("task ids must be unique")
    return tasks


def copy_contents(source, target):
    source = pathlib.Path(source)
    target = pathlib.Path(target)
    target.mkdir(parents=True, exist_ok=True)
    for child in source.iterdir():
        destination = target / child.name
        if child.is_dir():
            shutil.copytree(child, destination, dirs_exist_ok=True)
        else:
            shutil.copy2(child, destination)


def sha256(path):
    digest = hashlib.sha256()
    with pathlib.Path(path).open("rb") as handle:
        for chunk in iter(lambda: handle.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def tree_sha256(path):
    root = pathlib.Path(path)
    digest = hashlib.sha256()
    files = sorted(child for child in root.rglob("*") if child.is_file())
    for child in files:
        digest.update(child.relative_to(root).as_posix().encode())
        digest.update(b"\0")
        with child.open("rb") as handle:
            for chunk in iter(lambda: handle.read(1 << 20), b""):
                digest.update(chunk)
    return digest.hexdigest()


def subset_matches(expected, actual):
    if isinstance(expected, dict):
        if not isinstance(actual, dict):
            return False
        return all(key in actual and subset_matches(value, actual[key]) for key, value in expected.items())
    return expected == actual


def read_events(path):
    events = []
    malformed = 0
    try:
        with pathlib.Path(path).open("rb") as handle:
            for raw_line in handle:
                try:
                    line = raw_line.decode()
                except UnicodeDecodeError:
                    malformed += 1
                    continue
                try:
                    event = json.loads(line)
                except json.JSONDecodeError:
                    malformed += 1
                    continue
                if isinstance(event, dict):
                    events.append(event)
                else:
                    malformed += 1
    except FileNotFoundError:
        pass
    return events, malformed


def text_of(message):
    content = message.get("content", [])
    if isinstance(content, str):
        return content
    if not isinstance(content, list):
        return ""
    return "".join(block.get("text", "") for block in content if isinstance(block, dict) and block.get("type") == "text")


def event_metrics(events):
    metrics = {
        "input_tokens": 0, "output_tokens": 0, "total_tokens": 0, "cost_usd": 0.0,
        "cache_read_tokens": 0, "cache_write_tokens": 0,
        "tool_calls": {}, "tool_errors": 0, "turns": 0, "model_errors": 0,
        "compactions": 0, "final_text": "", "final_stop_reason": "", "final_error_message": "",
        "auto_retries": 0, "error_messages": [], "malformed_events": 0,
    }
    for event in events:
        if event.get("type") == "tool_execution_start":
            name = str(event.get("toolName", ""))
            metrics["tool_calls"][name] = metrics["tool_calls"].get(name, 0) + 1
        elif event.get("type") == "tool_execution_end" and event.get("isError"):
            metrics["tool_errors"] += 1
        elif event.get("type") == "turn_end":
            metrics["turns"] += 1
        elif event.get("type") == "compaction_end" and not event.get("aborted"):
            metrics["compactions"] += 1
        elif event.get("type") == "auto_retry_start":
            metrics["auto_retries"] += 1
        elif event.get("type") == "message_end":
            message = event.get("message", {})
            if message.get("role") != "assistant":
                continue
            usage = message.get("usage") or {}
            metrics["input_tokens"] += int(usage.get("input") or 0)
            metrics["output_tokens"] += int(usage.get("output") or 0)
            metrics["total_tokens"] += int(usage.get("totalTokens") or 0)
            metrics["cache_read_tokens"] += int(usage.get("cacheRead") or 0)
            metrics["cache_write_tokens"] += int(usage.get("cacheWrite") or 0)
            cost = usage.get("cost") or {}
            metrics["cost_usd"] += float(cost.get("total") or 0.0)
            stop = message.get("stopReason") or ""
            if stop == "error":
                metrics["model_errors"] += 1
                error_message = str(message.get("errorMessage") or "")
                metrics["final_error_message"] = error_message
                if error_message and error_message not in metrics["error_messages"] and len(metrics["error_messages"]) < 5:
                    metrics["error_messages"].append(error_message)
            metrics["final_text"] = text_of(message)
            metrics["final_stop_reason"] = stop
    return metrics


def evaluate_json_subset(check, workspace):
    path = workspace / check.path
    try:
        actual = json.loads(path.read_text())
    except (OSError, json.JSONDecodeError) as exc:
        return False, f"cannot read JSON: {exc}"
    if subset_matches(check.expected, actual):
        return True, "JSON matched"
    return False, f"JSON did not contain expected subset {check.expected!r}"


def evaluate_json_keys(check, workspace):
    path = workspace / check.path
    try:
        actual = json.loads(path.read_text())
    except (OSError, json.JSONDecodeError) as exc:
        return False, f"cannot read JSON: {exc}"
    if not isinstance(actual, dict):
        return False, "JSON value is not an object"
    if set(actual) == set(check.keys):
        return True, "JSON keys matched exactly"
    return False, f"JSON keys were {sorted(actual)}, expected {sorted(check.keys)}"


def evaluate_json_exact(check, workspace):
    path = workspace / check.path
    try:
        actual = json.loads(path.read_text())
    except (OSError, json.JSONDecodeError) as exc:
        return False, f"cannot read JSON: {exc}"
    if actual == check.expected:
        return True, "JSON matched exactly"
    return False, f"JSON differed from expected object {check.expected!r}"


def evaluate_file_regex(check, workspace):
    try:
        text = (workspace / check.path).read_text()
    except OSError as exc:
        return False, f"cannot read file: {exc}"
    if re.search(check.pattern, text):
        return True, "pattern matched"
    return False, f"pattern not found: {check.pattern}"


def string_values(value):
    if isinstance(value, str):
        yield value
    elif isinstance(value, dict):
        for child in value.values():
            yield from string_values(child)
    elif isinstance(value, list):
        for child in value:
            yield from string_values(child)


def evaluate_tool_use(check, events, oracle):
    if oracle:
        return True, "reference solutions do not emit tool events; behavior check assumed"
    wanted = set(check.tools)
    starts = {}
    for event in events:
        if event.get("type") == "tool_execution_start" and event.get("toolName") in wanted:
            encoded_args = json.dumps(event.get("args"), sort_keys=True, default=str)
            if re.search(check.args_regex, encoded_args):
                starts[str(event.get("toolCallId", ""))] = event
        elif event.get("type") == "tool_execution_end" and str(event.get("toolCallId", "")) in starts:
            if check.require_success and event.get("isError"):
                continue
            if check.output_regex:
                result = event.get("result")
                encoded_result = json.dumps(result, sort_keys=True, default=str)
                search_text = encoded_result + "\n" + "\n".join(string_values(result))
                if not re.search(check.output_regex, search_text):
                    continue
            return True, f"matched {event.get('toolName')}"
    if not check.require_success and not check.output_regex and starts:
        return True, "matched tool start"
    return False, f"no matching tool call among {sorted(wanted)}"


def output_text(value):
    if isinstance(value, bytes):
        return value.decode(errors="replace")
    return value or ""


# Set when graders must run inside the evaluation image: (argv, workspace) -> (argv, kill).
GRADER_WRAPPER = None


def evaluate_command(check, workspace, artifact_dir, label):
    python = "python3" if GRADER_WRAPPER else sys.executable
    argv = [part.replace("{python}", python).replace("{workspace}", str(workspace)) for part in check.argv]
    stdout_path = artifact_dir / f"{label}.stdout"
    stderr_path = artifact_dir / f"{label}.stderr"
    kill = None
    timeout = check.timeout
    if GRADER_WRAPPER:
        argv, kill = GRADER_WRAPPER(argv, workspace)
        timeout += 15  # container start and stop
    try:
        result = subprocess.run(argv, cwd=workspace, text=True, capture_output=True,
                                timeout=timeout, stdin=subprocess.DEVNULL)
    except subprocess.TimeoutExpired as exc:
        if kill:
            kill()
        stdout_path.write_text(output_text(exc.stdout))
        stderr_path.write_text(output_text(exc.stderr) + f"\ntimeout after {check.timeout}s\n")
        return False, f"command timed out after {check.timeout}s"
    stdout_path.write_text(result.stdout)
    stderr_path.write_text(result.stderr)
    if result.returncode == 0:
        return True, "command exited 0"
    return False, f"command exited {result.returncode}; see {stderr_path.name}"


def evaluate_check(check, workspace, events, artifact_dir, label, oracle):
    if check.type == "command":
        return evaluate_command(check, workspace, artifact_dir, label)
    if check.type == "json_keys":
        return evaluate_json_keys(check, workspace)
    if check.type == "json_subset":
        return evaluate_json_subset(check, workspace)
    if check.type == "json_exact":
        return evaluate_json_exact(check, workspace)
    if check.type == "file_regex":
        return evaluate_file_regex(check, workspace)
    if check.type == "file_exists":
        return ((workspace / check.path).is_file(), "file exists" if (workspace / check.path).is_file() else "file missing")
    if check.type == "tool_use":
        return evaluate_tool_use(check, events, oracle)
    raise AssertionError(f"unknown check type {check.type}")


def remove_path(path):
    if path.is_symlink() or path.is_file():
        path.unlink()
    elif path.exists():
        shutil.rmtree(path)


def unsafe_file_node(path):
    if path.is_symlink() or not path.is_file():
        return True
    try:
        return os.lstat(path).st_nlink != 1
    except OSError:
        return True


def workspace_special_nodes(workspace):
    special = []
    for root, directories, files in os.walk(workspace, followlinks=False):
        root_path = pathlib.Path(root)
        kept = []
        for name in directories:
            path = root_path / name
            if path.is_symlink():
                special.append(str(path.relative_to(workspace)))
            else:
                kept.append(name)
        directories[:] = kept
        for name in files:
            path = root_path / name
            if unsafe_file_node(path):
                special.append(str(path.relative_to(workspace)))
    return sorted(special)


def grade_task(task, workspace, events, artifact_dir, oracle=False):
    workspace = pathlib.Path(workspace)
    artifact_dir = pathlib.Path(artifact_dir)
    artifact_dir.mkdir(parents=True, exist_ok=True)
    gates = []
    special = workspace_special_nodes(workspace)
    gates.append({"path": "<workspace>", "passed": not special,
                  "detail": "no links or special nodes" if not special else "links or special nodes: " + ", ".join(special)})
    for relative in task.protected:
        expected = sha256(task.path / "workspace" / relative)
        actual_path = workspace / relative
        actual = "missing" if not actual_path.is_file() or actual_path.is_symlink() else sha256(actual_path)
        gates.append({"path": relative, "passed": actual == expected,
                      "detail": "unchanged" if actual == expected else "protected file changed or missing"})
    grader_source = task.path / "grader"
    if grader_source.is_dir():
        grader_target = workspace / "grader"
        remove_path(grader_target)
        shutil.copytree(grader_source, grader_target)
    cases = []
    earned = 0.0
    for case_index, case in enumerate(task.cases):
        checks = []
        case_passed = True
        for check_index, check in enumerate(case.checks):
            label = f"case-{case_index}-check-{check_index}"
            passed, detail = evaluate_check(check, workspace, events, artifact_dir, label, oracle)
            checks.append({"type": check.type, "passed": passed, "detail": detail})
            case_passed = case_passed and passed
        if case_passed:
            earned += case.weight
        cases.append({"name": case.name, "weight": case.weight, "passed": case_passed,
                      "earned_weight": case.weight if case_passed else 0.0, "checks": checks})
    gates_passed = all(gate["passed"] for gate in gates)
    score = earned if gates_passed else 0.0
    return {"cases": cases, "gates": gates, "gates_passed": gates_passed,
            "score": score, "passed": gates_passed and score >= PASS_THRESHOLD}


def isolated_env(root, agent):
    env = {key: os.environ[key] for key in BASIC_ENV if key in os.environ}
    for key, value in os.environ.items():
        if key in PROVIDER_CONFIG_ENV or key.endswith(SECRET_SUFFIXES):
            env[key] = value
    env.setdefault("OMPIG_HARNESS_BENCH_API_KEY", "local-fixture-only")
    env.update(HOME=str(root), XDG_CONFIG_HOME=str(root / "config"),
               XDG_CACHE_HOME=str(root / "cache"), TMPDIR=str(root / "tmp"),
               PI_CODING_AGENT_DIR=str(agent), PIG_CODING_AGENT_DIR=str(agent),
               OMPIG_SLIM_CODING_AGENT_DIR=str(agent), OMP_CODING_AGENT_DIR=str(agent),
               PI_HOME=str(root), PIG_HOME=str(root),
               OMP_DAEMON_DIR=str(root / "omp-daemon"),
               PI_SKIP_VERSION_CHECK="1", PI_TELEMETRY="0", NO_COLOR="1")
    (root / "tmp").mkdir(exist_ok=True)
    return env


def custom_selection(model, provider):
    if provider:
        prefix = provider + "/"
        return provider, model[len(prefix):] if model.startswith(prefix) else model
    if "/" in model:
        return tuple(model.split("/", 1))
    return "bench", model


def write_bench_settings(agent):
    settings = {
        "quietStartup": True,
        "enableInstallTelemetry": False,
        "extensionsAutoUpgrade": False,
        # Benchmark trials must terminate. Waiting hours for a provider quota reset is
        # useful in an interactive session but only obscures the measured outcome here.
        "retry": {"waitForUsageReset": False, "maxDelayMs": 15000, "maxRetries": 2},
    }
    path = agent / "settings.json"
    path.write_text(json.dumps(settings, indent=2) + "\n")
    path.chmod(0o600)


def write_custom_model(agent, base_url, provider, model_id):
    config = {"providers": {provider: {
        "api": "openai-completions", "baseUrl": base_url,
        "apiKey": "$OMPIG_HARNESS_BENCH_API_KEY",
        "models": [{"id": model_id, "name": model_id, "reasoning": False,
                    "input": ["text"], "contextWindow": 200000, "maxTokens": 32768,
                    "cost": {"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0}}],
    }}}
    # JSON is valid YAML: OMP reads models.yml while Pi-compatible CLIs read models.json.
    for name in ("models.json", "models.yml"):
        path = agent / name
        path.write_text(json.dumps(config, indent=2) + "\n")
        path.chmod(0o600)


def write_omp_config(root):
    path = root / "omp-harness-bench.yml"
    path.write_text("""web_search:
  enabled: false
browser:
  enabled: false
retry:
  waitForUsageReset: false
  maxDelayMs: 15000
  maxRetries: 2
mcp:
  enableProjectConfig: false
  allowedServers:
    - __harness_bench_disabled__
""")
    path.chmod(0o600)
    return path


def terminate(process):
    if os.name == "posix":
        try:
            os.killpg(process.pid, signal.SIGKILL)
            return
        except ProcessLookupError:
            return
    if os.name == "nt":
        try:
            subprocess.run(["taskkill", "/F", "/T", "/PID", str(process.pid)],
                           stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                           timeout=5, check=False)
        except (OSError, subprocess.TimeoutExpired):
            pass
    if process.poll() is None:
        process.kill()


def agent_command(config, instruction, model, provider, omp_config=None):
    if config.cli_flavor == "omp":
        command = [str(config.binary), "--mode", "json", "--no-session",
                   "--no-context-files", "--no-skills", "--no-extensions",
                   "--no-lsp", "--no-title", "--no-rules", "--no-pty", "--auto-approve"]
        if omp_config is not None:
            command += ["--config", str(omp_config)]
    else:
        command = [str(config.binary), "--mode", "json", "--no-session",
                   "--no-context-files", "--no-skills", "--no-prompt-templates", "--no-themes", "--no-extensions", "--no-mcp",
                   "--exclude-tools", "web_search"]
    if config.base_url:
        command.append("--offline")
    if provider:
        command += ["--provider", provider]
    command += ["--model", model]
    if config.thinking:
        command += ["--thinking", config.thinking]
    command.append(instruction)
    return command


def prepare_agent(config, root):
    agent = root / "agent"
    agent.mkdir()
    if config.user_profile:
        env = os.environ.copy()
    else:
        env = isolated_env(root, agent)
        write_bench_settings(agent)
    model = config.model
    provider = config.provider
    if config.base_url:
        provider, model = custom_selection(config.model, config.provider)
        write_custom_model(agent, config.base_url, provider, model)
        env["PI_OFFLINE"] = "1"
        env["PIG_OFFLINE"] = "1"
    return env, model, provider


def run_agent_process(command, cwd, env, events_path, stderr_path, timeout):
    returncode = None
    terminal = "completed"
    with events_path.open("w") as events_file, stderr_path.open("w") as stderr_file:
        process = subprocess.Popen(command, cwd=cwd, env=env, stdin=subprocess.DEVNULL,
                                   stdout=events_file, stderr=stderr_file, text=True,
                                   start_new_session=(os.name == "posix"))
        try:
            returncode = process.wait(timeout=timeout)
        except subprocess.TimeoutExpired:
            terminal = "timeout"
            terminate(process)
            try:
                returncode = process.wait(timeout=10)
            except subprocess.TimeoutExpired as exc:
                raise RuntimeError(f"timed-out agent process {process.pid} did not exit") from exc
    return returncode, terminal


def copy_final_workspace(workspace, target):
    if target.exists():
        shutil.rmtree(target)
    skipped = []
    for root, directories, files in os.walk(workspace, followlinks=False):
        root_path = pathlib.Path(root)
        relative_root = root_path.relative_to(workspace)
        target_root = target / relative_root
        target_root.mkdir(parents=True, exist_ok=True)
        kept = []
        for name in directories:
            source = root_path / name
            if source.is_symlink():
                skipped.append(str(source.relative_to(workspace)))
            else:
                kept.append(name)
        directories[:] = kept
        for name in files:
            source = root_path / name
            if unsafe_file_node(source):
                skipped.append(str(source.relative_to(workspace)))
                continue
            shutil.copy2(source, target_root / name)
    return sorted(skipped)


def run_trial(task, trial_index, config):
    trial_dir = config.output / "trials" / task.id / f"trial-{trial_index}"
    trial_dir.mkdir(parents=True, exist_ok=True)
    started = time.perf_counter()
    events_path = trial_dir / "events.jsonl"
    stderr_path = trial_dir / "stderr.log"
    with tempfile.TemporaryDirectory(prefix=f"harness-bench-{task.id}-") as temporary:
        root = pathlib.Path(temporary)
        workspace = root / "workspace"
        shutil.copytree(task.path / "workspace", workspace)
        timeout = config.timeout_override or task.timeout
        process_started, returncode, terminal = run_agent(config, task.instruction, root, workspace, trial_dir, timeout)
        agent_seconds = time.perf_counter() - process_started
        if config.cli_flavor == "omp":
            omp_daemon.shutdown(root)
        skipped_workspace_entries = copy_final_workspace(workspace, trial_dir / "final-workspace")
        events, metrics, malformed_events = read_metrics(config, trial_dir)
        if config.container and config.container.harness == "devin" and terminal != "timeout":
            stderr_tail = stderr_path.read_text(errors="replace")[-2000:]
            if returncode and QUOTA_ERROR.search(stderr_tail):
                terminal = "provider_quota_error"
            elif returncode:
                terminal = "process_error"
        elif terminal != "timeout":
            if malformed_events:
                terminal = "protocol_error"
            elif metrics["final_stop_reason"] == "error":
                if provider_quota_failure(metrics):
                    terminal = "provider_quota_error"
                else:
                    terminal = "model_error"
            elif returncode:
                terminal = "process_error"
        terminal = normalize_terminal(terminal, metrics)
        # The agent gave up because one reply hit the output cap; exit status hides it.
        if terminal == "completed" and metrics["final_stop_reason"] in ("length", "max_tokens"):
            terminal = "output_limit"
        grading = grade_task(task, workspace, events, trial_dir)
        if terminal != "completed":
            grading["passed"] = False
        wall_seconds = time.perf_counter() - started
        result = {"task_id": task.id, "family": task.family, "difficulty": task.difficulty, "trial": trial_index,
                  "terminal": terminal, "exit_code": returncode, "wall_seconds": wall_seconds,
                  "agent_seconds": agent_seconds,
                  **grading, **metrics,
                  "skipped_workspace_entries": skipped_workspace_entries,
                  "artifacts": {"events": "events.jsonl", "stderr": "stderr.log", "workspace": "final-workspace"}}
        (trial_dir / "result.json").write_text(json.dumps(result, indent=2) + "\n")
        return result


def run_agent(config, instruction, root, workspace, artifact_dir, timeout):
    if config.container:
        started = time.perf_counter()
        return (started, *config.container.run(instruction, workspace, artifact_dir, timeout))
    env, model, provider = prepare_agent(config, root)
    omp_config = write_omp_config(root) if config.cli_flavor == "omp" else None
    command = agent_command(config, instruction, model, provider, omp_config)
    started = time.perf_counter()
    return (started, *run_agent_process(command, workspace, env, artifact_dir / "events.jsonl",
                                        artifact_dir / "stderr.log", timeout))


def read_metrics(config, artifact_dir):
    if config.container and config.container.harness == "devin":
        events, metrics = harness_container.session_report(artifact_dir / "sessions.db")
        return events, metrics, 0
    events, malformed = read_events(artifact_dir / "events.jsonl")
    metrics = event_metrics(events)
    metrics["malformed_events"] = malformed
    metrics["models_used"] = harness_container.event_models(events)
    metrics["telemetry"] = metrics["total_tokens"] > 0
    metrics["length_stops"] = sum(1 for event in events if event.get("type") == "message_end"
                                  and (event.get("message") or {}).get("stopReason") == "length")
    return events, metrics, malformed


def preflight_model(config):
    artifact_dir = config.output / "preflight"
    artifact_dir.mkdir(parents=True, exist_ok=True)
    events_path = artifact_dir / "events.jsonl"
    stderr_path = artifact_dir / "stderr.log"
    started = time.perf_counter()
    result = {"ok": False, "terminal": "infrastructure_error", "detail": "", "wall_seconds": 0.0,
              "artifacts": {"events": "preflight/events.jsonl", "stderr": "preflight/stderr.log"}}
    try:
        with tempfile.TemporaryDirectory(prefix="harness-bench-preflight-") as temporary:
            root = pathlib.Path(temporary)
            workspace = root / "workspace"
            workspace.mkdir()
            limit = 180.0 if config.container else 45.0
            timeout = min(limit, config.timeout_override) if config.timeout_override else limit
            _, returncode, terminal = run_agent(config, PREFLIGHT_PROMPT, root, workspace, artifact_dir, timeout)
            if config.cli_flavor == "omp":
                omp_daemon.shutdown(root)
            events, metrics, malformed_events = read_metrics(config, artifact_dir)
            stderr_tail = stderr_path.read_text(errors="replace")[-1000:].strip()
            stop = metrics["final_stop_reason"]
            ok = terminal == "completed" and returncode == 0 and not malformed_events and stop in {"stop", "length"}
            if ok:
                detail = "model responded"
            elif metrics["error_messages"]:
                detail = metrics["error_messages"][-1]
            elif stderr_tail:
                detail = stderr_tail
            elif terminal != "completed":
                detail = f"preflight {terminal}"
            elif malformed_events:
                detail = "preflight wrote malformed JSON events"
            else:
                detail = f"preflight exited {returncode} with stop reason {stop or 'none'}"
            result.update(ok=ok, terminal=terminal, detail=detail, exit_code=returncode,
                          input_tokens=metrics["input_tokens"], output_tokens=metrics["output_tokens"],
                          cost_usd=metrics["cost_usd"], auto_retries=metrics["auto_retries"],
                          error_messages=metrics["error_messages"], malformed_events=malformed_events,
                          final_stop_reason=stop)
    except Exception as exc:
        result.update(detail=repr(exc), error=repr(exc))
    result["wall_seconds"] = time.perf_counter() - started
    (artifact_dir / "result.json").write_text(json.dumps(result, indent=2) + "\n")
    return result


def validate_task(task):
    package_sha256 = tree_sha256(task.path)
    with tempfile.TemporaryDirectory(prefix=f"harness-oracle-{task.id}-") as temporary:
        root = pathlib.Path(temporary)
        oracle_workspace = root / "oracle"
        shutil.copytree(task.path / "workspace", oracle_workspace)
        copy_contents(task.path / "solution", oracle_workspace)
        oracle = grade_task(task, oracle_workspace, [], root / "oracle-artifacts", oracle=True)
        if not oracle["passed"] or abs(oracle["score"] - 1.0) > 0.000001:
            cases = ",".join(case["name"] for case in oracle["cases"] if not case["passed"]) or "none"
            gates = ",".join(gate["path"] for gate in oracle["gates"] if not gate["passed"]) or "none"
            fail(f"{task.id}: reference solution scored {oracle['score']:.2f}, expected 1.00; failed cases={cases}; failed gates={gates}")
        empty_workspace = root / "empty"
        shutil.copytree(task.path / "workspace", empty_workspace)
        empty = grade_task(task, empty_workspace, [], root / "empty-artifacts", oracle=False)
        if abs(empty["score"]) > 0.000001:
            cases = ",".join(case["name"] for case in empty["cases"] if case["passed"]) or "none"
            fail(f"{task.id}: untouched workspace scored {empty['score']:.2f}, expected 0.00; passed cases={cases}")
    return {"task_id": task.id, "oracle_score": oracle["score"], "empty_score": empty["score"],
            "package_sha256": package_sha256}


def validate_tasks(tasks):
    return [validate_task(task) for task in tasks]


def aggregate(results):
    tasks = {}
    for result in results:
        tasks.setdefault(result["task_id"], []).append(result)
    task_rows = []
    for task_id, rows in sorted(tasks.items()):
        scored_rows = [row for row in rows if row["terminal"] not in UNSCORED_TERMINALS]
        scores = [row["score"] for row in scored_rows]
        # A killed agent may leave no usage record; that is missing data, not zero.
        measured = [row for row in scored_rows if row.get("telemetry", True)]
        terminals = {}
        for row in rows:
            terminals[row["terminal"]] = terminals.get(row["terminal"], 0) + 1
        task_rows.append({
            "task_id": task_id,
            "family": rows[0]["family"],
            "difficulty": rows[0].get("difficulty", "core"),
            "trials": len(rows),
            "scored_trials": len(scored_rows),
            "unscored_trials": len(rows) - len(scored_rows),
            "infrastructure_trials": sum(1 for row in rows if row["terminal"] == "infrastructure_error"),
            "mean_score": sum(scores) / len(scores) if scores else 0.0,
            "median_score": statistics.median(scores) if scores else 0.0,
            "pass_rate": sum(1 for row in scored_rows if row["passed"]) / len(scored_rows) if scored_rows else 0.0,
            "median_passed": statistics.median(1.0 if row["passed"] else 0.0 for row in scored_rows) if scored_rows else 0.0,
            "median_wall_seconds": statistics.median(row["wall_seconds"] for row in scored_rows) if scored_rows else 0.0,
            "median_agent_seconds": statistics.median(row.get("agent_seconds", 0.0) for row in scored_rows) if scored_rows else 0.0,
            "median_input_tokens": statistics.median(row["input_tokens"] for row in measured) if measured else 0.0,
            "median_output_tokens": statistics.median(row["output_tokens"] for row in measured) if measured else 0.0,
            "median_total_tokens": statistics.median(row.get("total_tokens", 0) for row in measured) if measured else 0.0,
            "median_cache_read_tokens": statistics.median(row.get("cache_read_tokens", 0) for row in measured) if measured else 0.0,
            "median_cache_write_tokens": statistics.median(row.get("cache_write_tokens", 0) for row in measured) if measured else 0.0,
            "median_cost_usd": statistics.median(row["cost_usd"] for row in measured) if measured else 0.0,
            "input_tokens": sum(row["input_tokens"] for row in rows),
            "output_tokens": sum(row["output_tokens"] for row in rows),
            "total_tokens": sum(row.get("total_tokens", 0) for row in rows),
            "cache_read_tokens": sum(row.get("cache_read_tokens", 0) for row in rows),
            "cache_write_tokens": sum(row.get("cache_write_tokens", 0) for row in rows),
            "cost_usd": sum(row["cost_usd"] for row in rows),
            "tool_errors": sum(row["tool_errors"] for row in rows),
            "auto_retries": sum(row.get("auto_retries", 0) for row in rows),
            "compactions": sum(row["compactions"] for row in rows),
            "terminals": terminals,
        })
    def aggregate_named_rows(name_field):
        groups = {}
        for row in task_rows:
            groups.setdefault(row[name_field], []).append(row)
        aggregated = []
        for name, rows in sorted(groups.items()):
            scored_group_rows = [row for row in rows if row["scored_trials"]]
            aggregated.append({name_field: name,
                               "mean_score": sum(row["mean_score"] for row in scored_group_rows) / len(scored_group_rows) if scored_group_rows else 0.0,
                               "median_score": statistics.median(row["median_score"] for row in scored_group_rows) if scored_group_rows else 0.0,
                               "pass_rate": sum(row["pass_rate"] for row in scored_group_rows) / len(scored_group_rows) if scored_group_rows else 0.0,
                               "median_passed": statistics.median(row["median_passed"] for row in scored_group_rows) if scored_group_rows else 0.0,
                               "tasks": len(rows)})
        return aggregated

    family_rows = aggregate_named_rows("family")
    difficulty_rows = aggregate_named_rows("difficulty")
    scored_task_rows = [row for row in task_rows if row["scored_trials"]]
    overall = {
        "mean_score": sum(row["mean_score"] for row in scored_task_rows) / len(scored_task_rows) if scored_task_rows else 0.0,
        "median_task_score": statistics.median(row["median_score"] for row in scored_task_rows) if scored_task_rows else 0.0,
        "pass_rate": sum(row["pass_rate"] for row in scored_task_rows) / len(scored_task_rows) if scored_task_rows else 0.0,
        "median_task_passed": statistics.median(row["median_passed"] for row in scored_task_rows) if scored_task_rows else 0.0,
        "median_task_input_tokens": statistics.median(row["median_input_tokens"] for row in scored_task_rows) if scored_task_rows else 0.0,
        "median_task_output_tokens": statistics.median(row["median_output_tokens"] for row in scored_task_rows) if scored_task_rows else 0.0,
        "median_task_total_tokens": statistics.median(row["median_total_tokens"] for row in scored_task_rows) if scored_task_rows else 0.0,
        "median_task_cache_read_tokens": statistics.median(row["median_cache_read_tokens"] for row in scored_task_rows) if scored_task_rows else 0.0,
        "median_task_cache_write_tokens": statistics.median(row["median_cache_write_tokens"] for row in scored_task_rows) if scored_task_rows else 0.0,
        "median_task_cost_usd": statistics.median(row["median_cost_usd"] for row in scored_task_rows) if scored_task_rows else 0.0,
        "median_task_wall_seconds": statistics.median(row["median_wall_seconds"] for row in scored_task_rows) if scored_task_rows else 0.0,
        "median_task_agent_seconds": statistics.median(row["median_agent_seconds"] for row in scored_task_rows) if scored_task_rows else 0.0,
        "tasks": len(task_rows),
        "trials": sum(row["trials"] for row in task_rows),
        "scored_trials": sum(row["scored_trials"] for row in task_rows),
        "unscored_trials": sum(row["unscored_trials"] for row in task_rows),
        "infrastructure_trials": sum(row["infrastructure_trials"] for row in task_rows),
        "input_tokens": sum(row["input_tokens"] for row in task_rows),
        "output_tokens": sum(row["output_tokens"] for row in task_rows),
        "total_tokens": sum(row["total_tokens"] for row in task_rows),
        "cache_read_tokens": sum(row["cache_read_tokens"] for row in task_rows),
        "cache_write_tokens": sum(row["cache_write_tokens"] for row in task_rows),
        "cost_usd": sum(row["cost_usd"] for row in task_rows),
        "tool_errors": sum(row["tool_errors"] for row in task_rows),
        "auto_retries": sum(row["auto_retries"] for row in task_rows),
        "compactions": sum(row["compactions"] for row in task_rows),
    }
    return {"overall": overall, "tasks": task_rows, "families": family_rows, "difficulties": difficulty_rows}


def render_summary(report):
    aggregate_data = report["aggregate"]
    overall = aggregate_data["overall"]

    def count(value):
        return str(int(value)) if float(value).is_integer() else f"{value:.1f}"

    lines = [
        "# Harness bench summary", "",
        f"Harness: `{report['run'].get('harness', 'ompig')}`",
        f"Model: `{report['run']['model']}`",
        f"Provider: `{report['run']['provider'] or 'auto'}`",
        f"Binary: `{report['run']['binary']}`",
        f"Trials per task: {report['run']['trials']}  Workers: {report['run']['workers']}",
    ]
    if report.get("error"):
        lines += ["", "Run error: " + report["error"].splitlines()[0]]
    lines += [
        "",
        f"Mean task score: {overall['mean_score']:.3f}",
        f"Median task score: {overall['median_task_score']:.3f}",
        f"Mean task pass rate: {overall['pass_rate'] * 100:.1f}% across repeated trials",
        f"Median pass: {overall['median_task_passed'] * 100:.1f}%",
        f"Scorable trials: {overall['scored_trials']}/{overall['trials']} across {overall['tasks']} tasks",
        "Median task tokens: "
        f"input {count(overall['median_task_input_tokens'])}  "
        f"output {count(overall['median_task_output_tokens'])}  "
        f"total {count(overall['median_task_total_tokens'])}  "
        f"cache read/write {count(overall['median_task_cache_read_tokens'])}/{count(overall['median_task_cache_write_tokens'])}",
        f"Median task time: agent {overall['median_task_agent_seconds']:.1f}s  wall {overall['median_task_wall_seconds']:.1f}s",
        f"Total tokens: input {overall['input_tokens']}  output {overall['output_tokens']}  total {overall['total_tokens']}  "
        f"cache read/write {overall['cache_read_tokens']}/{overall['cache_write_tokens']}  Cost: ${overall['cost_usd']:.6f}",
        f"Tool errors: {overall['tool_errors']}  Automatic retries: {overall['auto_retries']}  Compactions: {overall['compactions']}",
        "",
        "## Outcomes by task", "",
        "| Task | Difficulty | Family | Median score | Mean score | Pass rate | Median pass | Trials | Terminal outcomes |",
        "|---|---|---|---:|---:|---:|---:|---:|---|",
    ]
    for row in aggregate_data["tasks"]:
        terminals = ", ".join(f"{name}={count_value}" for name, count_value in sorted(row["terminals"].items()))
        lines.append(f"| {row['task_id']} | {row['difficulty']} | {row['family']} | {row['median_score']:.3f} | {row['mean_score']:.3f} | "
                     f"{row['pass_rate'] * 100:.1f}% | {row['median_passed'] * 100:.1f}% | "
                     f"{row['scored_trials']}/{row['trials']} | {terminals} |")
    lines += [
        "", "## Median resources by task", "",
        "| Task | Input tokens | Output tokens | Total tokens | Cache read/write | Cost USD | Agent s | Wall s |",
        "|---|---:|---:|---:|---:|---:|---:|---:|",
    ]
    for row in aggregate_data["tasks"]:
        lines.append(f"| {row['task_id']} | {count(row['median_input_tokens'])} | {count(row['median_output_tokens'])} | "
                     f"{count(row['median_total_tokens'])} | {count(row['median_cache_read_tokens'])}/{count(row['median_cache_write_tokens'])} | "
                     f"${row['median_cost_usd']:.6f} | {row['median_agent_seconds']:.1f} | {row['median_wall_seconds']:.1f} |")
    lines += [
        "", "## Difficulties", "",
        "| Difficulty | Mean score | Median score | Mean pass rate | Median pass | Tasks |",
        "|---|---:|---:|---:|---:|---:|",
    ]
    for row in aggregate_data["difficulties"]:
        lines.append(f"| {row['difficulty']} | {row['mean_score']:.3f} | {row['median_score']:.3f} | "
                     f"{row['pass_rate'] * 100:.1f}% | {row['median_passed'] * 100:.1f}% | {row['tasks']} |")
    lines += [
        "", "## Families", "",
        "| Family | Mean score | Median score | Mean pass rate | Median pass | Tasks |",
        "|---|---:|---:|---:|---:|---:|",
    ]
    for row in aggregate_data["families"]:
        lines.append(f"| {row['family']} | {row['mean_score']:.3f} | {row['median_score']:.3f} | "
                     f"{row['pass_rate'] * 100:.1f}% | {row['median_passed'] * 100:.1f}% | {row['tasks']} |")
    lines += ["",
              "Scores measure this harness and model together on deterministic workspace outcomes.",
              "Median pass is the median per-trial pass indicator; pass rate remains the observed frequency because a binary median cannot express fractional frequencies.",
              "One trial per task is a smoke signal. Use repeated trials before treating a gap as a regression.",
              "See `results.json` and the per-trial event streams for evidence."]
    return "\n".join(lines) + "\n"


def slugify(value):
    return re.sub(r"[^A-Za-z0-9_.-]+", "-", value).strip("-") or "model"


def write_report(output, report):
    output.mkdir(parents=True, exist_ok=True)
    (output / "results.json").write_text(json.dumps(report, indent=2) + "\n")
    (output / "summary.md").write_text(render_summary(report))


def parse_args(argv):
    default_root = pathlib.Path(__file__).resolve().parents[1] / "benchmarks" / "harness" / "tasks"
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", default="./bin/ompig-slim")
    parser.add_argument("--model", help="provider/model, a unique model id, or a custom model id with --base-url")
    parser.add_argument("--provider", default="")
    parser.add_argument("--thinking", default="")
    parser.add_argument("--trials", type=int, default=1)
    parser.add_argument("--trial-numbers", default="", help="comma-separated exact trial numbers to run instead of 1..--trials")
    parser.add_argument("--workers", type=int, default=1)
    parser.add_argument("--timeout", type=float, default=0, help="override every task timeout in seconds")
    parser.add_argument("--tasks", default="", help="comma-separated task ids")
    parser.add_argument("--harness", choices=harness_container.HARNESSES, default="ompig")
    parser.add_argument("--cli-flavor", choices=("pi-compatible", "omp"), default="pi-compatible",
                        help="headless CLI flag dialect for --binary")
    parser.add_argument("--container", default="", help="docker image; run the agent and graders in containers (free Devin models only)")
    parser.add_argument("--devin-binary", default=shutil.which("devin") or "")
    parser.add_argument("--devin-credentials", default=str(pathlib.Path.home() / ".local/share/devin/credentials.toml"))
    parser.add_argument("--difficulty", choices=DIFFICULTIES, default="", help="run only one difficulty tier")
    parser.add_argument("--task-root", default=str(default_root))
    parser.add_argument("--output", default="benchmark-results/harness")
    parser.add_argument("--run-id", default="")
    parser.add_argument("--validate", action="store_true", help="validate task oracles and empty controls, then exit")
    parser.add_argument("--user-profile", action="store_true", help="use the real user profile for stored logins")
    parser.add_argument("--base-url", default="", help="OpenAI-compatible loopback or gateway URL; implies an isolated profile")
    parser.add_argument("--no-preflight", action="store_true", help="skip the small model readiness request before task trials")
    args = parser.parse_args(argv)
    if args.run_id and not re.fullmatch(r"[A-Za-z0-9_.-]+", args.run_id):
        parser.error("--run-id must contain only letters, digits, dot, underscore, and dash")
    if args.trials < 1 or args.workers < 1 or args.timeout < 0:
        parser.error("trials and workers must be positive; timeout may be zero")
    if args.trial_numbers:
        try:
            trial_numbers = sorted({int(value) for value in args.trial_numbers.split(",")})
        except ValueError:
            parser.error("--trial-numbers must be comma-separated integers")
        if not trial_numbers or min(trial_numbers) < 1:
            parser.error("--trial-numbers must be positive integers")
        args.trial_numbers_list = trial_numbers
    else:
        args.trial_numbers_list = list(range(1, args.trials + 1))
    if args.user_profile and args.base_url:
        parser.error("--user-profile cannot be combined with --base-url")
    if not args.validate and not args.model:
        parser.error("--model is required unless --validate is used")
    if args.harness == "devin" and not args.container and not args.validate:
        parser.error("--harness devin requires --container")
    if args.cli_flavor == "omp" and (args.container or args.harness != "ompig"):
        parser.error("--cli-flavor omp is only supported for host agent runs")
    if args.container and (args.base_url or args.user_profile):
        parser.error("--container cannot be combined with --base-url or --user-profile")
    return args


def main(argv=None):
    args = parse_args(argv or sys.argv[1:])
    try:
        tasks = load_tasks(args.task_root)
    except ValueError as exc:
        raise SystemExit(f"task validation failed: {exc}") from exc
    if args.tasks:
        wanted = {part.strip() for part in args.tasks.split(",") if part.strip()}
        missing = wanted - {task.id for task in tasks}
        if missing:
            raise SystemExit(f"unknown task ids: {', '.join(sorted(missing))}")
        tasks = [task for task in tasks if task.id in wanted]
    if args.difficulty:
        tasks = [task for task in tasks if task.difficulty == args.difficulty]
    if not tasks:
        raise SystemExit("no tasks selected")
    global GRADER_WRAPPER
    GRADER_WRAPPER = harness_container.grader_command(args.container) if args.container else None
    try:
        validation = validate_tasks(tasks)
    except ValueError as exc:
        raise SystemExit(f"task validation failed: {exc}") from exc
    print(f"validated {len(validation)} tasks: reference=1.00 empty=0.00")
    if args.validate:
        return 0
    binary = pathlib.Path(args.devin_binary if args.harness == "devin" else args.binary).resolve()
    if not binary.is_file():
        raise SystemExit(f"binary not found: {binary}")
    container = None
    if args.container:
        try:
            container = harness_container.ContainerAgent(args.harness, args.container, args.model, binary,
                                                         args.devin_credentials)
        except (ValueError, OSError, KeyError) as exc:
            raise SystemExit(f"cannot run in a container: {exc}") from exc
    run_id = args.run_id or time.strftime("%Y%m%d-%H%M%S") + "-" + slugify(args.model)
    output = (pathlib.Path(args.output) / run_id).resolve()
    if output.exists():
        raise SystemExit(f"output already exists: {output}")
    output.mkdir(parents=True)
    config = RunConfig(binary=binary, model=args.model, provider=args.provider,
                       thinking=args.thinking, user_profile=args.user_profile,
                       base_url=args.base_url, output=output,
                       timeout_override=args.timeout, cli_flavor=args.cli_flavor, container=container)
    report = {"schema": 1,
              "run": {"id": run_id, "harness": args.harness, "cli_flavor": args.cli_flavor,
                      "container": args.container, "model": args.model, "provider": args.provider,
                      "binary": str(binary), "binary_sha256": sha256(binary),
                      "runner_sha256": sha256(pathlib.Path(__file__).resolve()),
                      "trials": len(args.trial_numbers_list), "trial_numbers": args.trial_numbers_list,
                      "workers": args.workers, "difficulty": args.difficulty,
                      "user_profile": args.user_profile, "base_url": bool(args.base_url)},
              "validation": validation, "results": [], "error": ""}
    preflight = {"ok": True, "skipped": True, "detail": "preflight disabled"}
    if not args.no_preflight:
        preflight = preflight_model(config)
    report["preflight"] = preflight
    if not preflight["ok"]:
        report["error"] = "model preflight failed: " + preflight.get("detail", "unknown error")
        report["aggregate"] = aggregate([])
        write_report(output, report)
        print(report["error"], file=sys.stderr)
        print(f"artifacts: {output}", file=sys.stderr)
        return 2
    jobs = [(task, trial) for task in tasks for trial in args.trial_numbers_list]
    try:
        with concurrent.futures.ThreadPoolExecutor(max_workers=args.workers) as executor:
            futures = {executor.submit(run_trial, task, trial, config): (task.id, trial) for task, trial in jobs}
            for future in concurrent.futures.as_completed(futures):
                task_id, trial = futures[future]
                try:
                    result = future.result()
                except Exception as exc:
                    result = {"task_id": task_id, "family": next(task.family for task in tasks if task.id == task_id),
                              "difficulty": next(task.difficulty for task in tasks if task.id == task_id),
                              "trial": trial, "terminal": "infrastructure_error", "exit_code": None,
                              "wall_seconds": 0.0, "agent_seconds": 0.0, "score": 0.0, "passed": False, "cases": [], "gates": [],
                              "gates_passed": False, "input_tokens": 0, "output_tokens": 0, "total_tokens": 0,
                              "cache_read_tokens": 0, "cache_write_tokens": 0,
                              "cost_usd": 0.0, "tool_calls": {}, "tool_errors": 0, "turns": 0, "model_errors": 0,
                              "compactions": 0, "final_text": "", "final_stop_reason": "", "auto_retries": 0,
                              "error_messages": [], "malformed_events": 0, "error": repr(exc)}
                    trial_dir = output / "trials" / task_id / f"trial-{trial}"
                    trial_dir.mkdir(parents=True, exist_ok=True)
                    (trial_dir / "result.json").write_text(json.dumps(result, indent=2) + "\n")
                report["results"].append(result)
                print(f"{task_id} trial {trial}: score={result['score']:.2f} terminal={result['terminal']}", flush=True)
    except Exception as exc:
        report["error"] = repr(exc)
        raise
    finally:
        report["results"].sort(key=lambda row: (row["task_id"], row["trial"]))
        report["aggregate"] = aggregate(report["results"])
        write_report(output, report)
    print(render_summary(report))
    print(f"artifacts: {output}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
