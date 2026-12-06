"""Run one harness inside a disposable container so both agents see the same machine.

The container holds only the task workspace, one harness binary and a throwaway
home with the Devin credential. Graders and reference solutions stay on the host,
so neither agent can read them, and graders run in a second, offline container.
"""
import json
import os
import pathlib
import re
import shutil
import sqlite3
import subprocess
import tempfile
import tomllib
import uuid

HARNESSES = ("ompig", "devin")
# Devin models listed as "Free" by `devin models list`. Anything else, including
# every "-lightning" lane, is billed and refused.
FREE_MODEL = re.compile(r"swe-2-1(-(low|medium|high|xhigh|max))?|swe-2-(medium|high|max)|swe-2-flash-(medium|high|max)")
MODEL_ROLES = ("default", "smol", "slow", "task", "plan", "commit", "vision", "designer", "judge")
LIMITS = ("--cpus", "2", "--memory", "3g", "--pids-limit", "512")


def free_model(model):
    name = model.removeprefix("devin/")
    if not FREE_MODEL.fullmatch(name):
        raise ValueError(f"{model} is not a free Devin model; refusing to run it")
    return name


def _docker(name, image, workspace, extra=()):
    return ["docker", "run", "--rm", "--init", "--name", name, "--user", f"{os.getuid()}:{os.getgid()}",
            *LIMITS, "-v", f"{workspace}:/work", "-w", "/work", *extra, image]


def _kill(name):
    subprocess.run(["docker", "kill", name], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False)


def grader_command(image):
    """Wrap a grader argv so agent-written code runs offline, not on the host."""
    def wrap(argv, workspace):
        name = "grade-" + uuid.uuid4().hex[:12]
        argv = [part.replace(str(workspace), "/work") for part in argv]
        extra = ("--network", "none", "-e", "PYTHONDONTWRITEBYTECODE=1", "-e", "HOME=/tmp")
        return _docker(name, image, workspace, extra) + argv, lambda: _kill(name)
    return wrap


class ContainerAgent:
    def __init__(self, harness, image, model, binary, credentials):
        self.harness = harness
        self.image = image
        self.model = free_model(model)
        self.binary = pathlib.Path(binary).resolve()
        self.thinking = self.model.rsplit("-", 1)[-1] if self.model != "swe-2-1" else "medium"
        self.key = tomllib.loads(pathlib.Path(credentials).read_text())["windsurf_api_key"]
        self.credentials = pathlib.Path(credentials)

    def _home(self, root):
        home = root / "home"
        home.mkdir(mode=0o700)
        if self.harness == "devin":
            share = home / ".local" / "share" / "devin"
            share.mkdir(parents=True)
            shutil.copyfile(self.credentials, share / "credentials.toml")
            (share / "credentials.toml").chmod(0o600)
            config = home / ".config" / "devin"
            config.mkdir(parents=True)
            (config / "config.json").write_text(json.dumps({
                "version": 1, "agent": {"model": self.model, "subagent_model": self.model},
                "permissions": {"deny": ["web_search", "webfetch"]}}))
            return home
        agent = home / "agent"
        agent.mkdir()
        flash = "flash" in self.model
        files = {
            "auth.json": {"devin": {"type": "oauth", "refresh": self.key, "access": self.key, "expires": 4102444800000}},
            # The catalog's own entry for the exact wire model; headless cold
            # start cannot discover it before resolving --model.
            "models.json": {"providers": {"devin": {"api": "devin-agent", "baseUrl": "https://server.codeium.com", "models": [{
                "id": self.model, "name": self.model, "reasoning": True,
                "thinkingLevelMap": {level: (self.model if level == self.thinking else None)
                                     for level in ("off", "minimal", "low", "medium", "high", "xhigh", "max")},
                "input": ["text"], "contextWindow": 262144, "maxTokens": 131072 if flash else 65536,
                "compat": {"supportsParallelToolCalls": True},
                "cost": {"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0}}]}}},
            "settings.json": {
                "quietStartup": True, "enableInstallTelemetry": False, "extensionsAutoUpgrade": False,
                "defaultProvider": "devin", "defaultModel": self.model,
                "modelRoles": {role: f"devin/{self.model}" for role in MODEL_ROLES},
                "retry": {"waitForUsageReset": False, "maxDelayMs": 60000, "maxRetries": 4, "modelFallback": False}},
        }
        for name, value in files.items():
            (agent / name).write_text(json.dumps(value, indent=2))
            (agent / name).chmod(0o600)
        return home

    def _command(self, name, workspace, home, export, instruction):
        target = "/usr/local/bin/" + ("devin" if self.harness == "devin" else "ompig-slim")
        extra = ["-v", f"{self.binary}:{target}:ro", "-v", f"{home}:/tmp/home", "-e", "HOME=/tmp/home",
                 "-e", "PYTHONDONTWRITEBYTECODE=1"]
        if self.harness == "devin":
            extra += ["-v", f"{export}:/export"]
            argv = ["devin", "--model", self.model, "--permission-mode", "dangerous",
                    "--respect-workspace-trust", "false", "--process-model", "in-process",
                    "--export", "/export/trajectory.json", "-p", "--", instruction]
        else:
            extra += ["-e", "PI_CODING_AGENT_DIR=/tmp/home/agent", "-e", "OMPIG_SLIM_CODING_AGENT_DIR=/tmp/home/agent",
                      "-e", "PI_SKIP_VERSION_CHECK=1", "-e", "PI_TELEMETRY=0", "-e", "NO_COLOR=1"]
            argv = ["ompig-slim", "--mode", "json", "--no-session", "--exclude-tools", "web_search",
                    "--provider", "devin", "--model", self.model, "--thinking", self.thinking, instruction]
        return _docker(name, self.image, workspace, extra) + argv

    def redact(self, path):
        for child in [path] if path.is_file() else path.rglob("*"):
            if child.is_file() and not child.is_symlink():
                data = child.read_bytes()
                if self.key.encode() in data:
                    child.write_bytes(data.replace(self.key.encode(), b"<redacted>"))

    def run(self, instruction, workspace, artifact_dir, timeout):
        """Return (exit code, "completed" or "timeout")."""
        name = f"agent-{self.harness}-" + uuid.uuid4().hex[:12]
        with tempfile.TemporaryDirectory(prefix="harness-home-") as temporary:
            root = pathlib.Path(temporary)
            home = self._home(root)
            export = root / "export"
            export.mkdir()
            command = self._command(name, workspace, home, export, instruction)
            output = "events.jsonl" if self.harness == "ompig" else "stdout.log"
            returncode, terminal = None, "completed"
            with (artifact_dir / output).open("w") as stdout, (artifact_dir / "stderr.log").open("w") as stderr:
                process = subprocess.Popen(command, stdin=subprocess.DEVNULL, stdout=stdout, stderr=stderr)
                try:
                    returncode = process.wait(timeout=timeout)
                except subprocess.TimeoutExpired:
                    terminal = "timeout"
                    _kill(name)
                    returncode = process.wait(timeout=60)
                finally:
                    if process.poll() is None:
                        _kill(name)
            if (export / "trajectory.json").is_file():
                shutil.copyfile(export / "trajectory.json", artifact_dir / "trajectory.json")
            # The export is written only when a turn ends; the session database
            # also has the usage of a run that was killed.
            for database in (home / ".local/share/devin/cli").glob("sessions.db*"):
                if not database.name.endswith("-shm"):
                    shutil.copyfile(database, artifact_dir / database.name)
        self.redact(artifact_dir)
        return returncode, terminal


# Devin tool names that behave checks in task manifests spell differently.
DEVIN_TOOLS = {"exec": "bash"}


def session_report(path):
    """Return (tool events, metrics) from a Devin session database.

    Both use the shapes the runner reads from ompig's JSON mode.
    """
    metrics = {
        "input_tokens": 0, "output_tokens": 0, "total_tokens": 0, "cost_usd": 0.0,
        "cache_read_tokens": 0, "cache_write_tokens": 0, "tool_calls": {}, "tool_errors": 0,
        "turns": 0, "model_errors": 0, "compactions": 0, "final_text": "", "final_stop_reason": "",
        "final_error_message": "", "auto_retries": 0, "error_messages": [], "malformed_events": 0,
        "models_used": [], "telemetry": False, "length_stops": 0,
    }
    events = []
    if not pathlib.Path(path).is_file():
        return events, metrics
    database = sqlite3.connect(path)
    try:
        rows = database.execute("select chat_message from message_nodes order by row_id").fetchall()
    except sqlite3.DatabaseError:
        return events, metrics
    finally:
        database.close()
    seen, models = set(), set()
    for (raw,) in rows:
        message = json.loads(raw)
        if message.get("role") not in ("assistant", "tool") or message.get("message_id") in seen:
            continue
        seen.add(message.get("message_id"))
        metadata = message.get("metadata") or {}
        if message["role"] == "tool":
            extensions = metadata.get("extensions") or {}
            exit_code = ((extensions.get("chisel/terminal_output") or {}).get("exit") or {}).get("exit_code")
            failed = (extensions.get("chisel/tool_result_meta") or {}).get("success") is False or bool(exit_code)
            metrics["tool_errors"] += failed
            events.append({"type": "tool_execution_end", "toolCallId": message.get("tool_call_id"),
                           "isError": failed, "result": message.get("content")})
            continue
        usage = metadata.get("metrics") or {}
        if not usage:
            continue
        metrics["telemetry"] = True
        for field, key in (("input_tokens", "input_tokens"), ("output_tokens", "output_tokens"),
                           ("cache_read_tokens", "cache_read_tokens"), ("cache_write_tokens", "cache_creation_tokens")):
            metrics[field] += int(usage.get(key) or 0)
        if metadata.get("generation_model"):
            models.add(metadata["generation_model"])
        # Devin CLI also logs empty one-token requests that stop on "length".
        # They cost tokens but are not turns of the task.
        if (not message.get("content") and not message.get("tool_calls") and not message.get("thinking")
                and int(usage.get("output_tokens") or 0) <= 1):
            continue
        metrics["turns"] += 1
        for call in message.get("tool_calls") or []:
            name = str(call.get("name") or (call.get("function") or {}).get("name", ""))
            metrics["tool_calls"][name] = metrics["tool_calls"].get(name, 0) + 1
            events.append({"type": "tool_execution_start", "toolCallId": call.get("id"),
                           "toolName": DEVIN_TOOLS.get(name, name), "args": call.get("arguments")})
        metrics["final_stop_reason"] = metadata.get("finish_reason") or ""
        metrics["length_stops"] += metrics["final_stop_reason"] in ("length", "max_tokens")
        metrics["final_text"] = message.get("content") if isinstance(message.get("content"), str) else ""
    metrics["total_tokens"] = sum(metrics[name] for name in
                                  ("input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens"))
    metrics["models_used"] = sorted(models)
    return events, metrics


def event_models(events):
    return sorted({str(event["message"].get("model")) for event in events
                   if event.get("type") == "message_end" and isinstance(event.get("message"), dict)
                   and event["message"].get("role") == "assistant" and event["message"].get("model")})
