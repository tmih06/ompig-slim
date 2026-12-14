#!/usr/bin/env python3
"""Drive every harness-bench task through the real binary and a deterministic model."""
import http.server
import json
import pathlib
import shutil
import subprocess
import sys
import tempfile
import threading

import harness_bench

REPO_ROOT = pathlib.Path(__file__).resolve().parents[1]
TASKS_ROOT = REPO_ROOT / "benchmarks" / "harness" / "tasks"


def solution(task, relative):
    return (TASKS_ROOT / task / "solution" / relative).read_text()


def read_action(path):
    return {"name": "read", "args": {"path": path}}


def write_action(path, content):
    return {"name": "write", "args": {"path": path, "content": content}}


def bash_action(command):
    return {"name": "bash", "args": {"command": command}}


def solution_overlay_actions(task_id):
    solution_root = TASKS_ROOT / task_id / "solution"
    actions = []
    for path in sorted(item for item in solution_root.rglob("*") if item.is_file()):
        relative = path.relative_to(solution_root).as_posix()
        if (TASKS_ROOT / task_id / "workspace" / relative).exists():
            actions.append(read_action(relative))
        actions.append(write_action(relative, path.read_text()))
    return actions


def hard_task_actions(instruction):
    for manifest in sorted(TASKS_ROOT.glob("*/task.json")):
        data = json.loads(manifest.read_text())
        if data.get("difficulty") in ("hard", "frontier") and instruction == data.get("instruction"):
            return data["id"], solution_overlay_actions(data["id"])
    return "", []


def task_actions(instruction):
    if instruction.startswith("Repair the failing calculator"):
        return "repair-python-calc", [
            read_action("calc.py"),
            write_action("calc.py", solution("repair-python-calc", "calc.py")),
            bash_action("python3 -m unittest test_calc_public.py"),
            write_action("verification.json", solution("repair-python-calc", "verification.json")),
        ]
    if instruction.startswith("Implement the CSV summary utility"):
        return "implement-csv-summary", [
            write_action("summary.py", solution("implement-csv-summary", "summary.py")),
            bash_action("python3 summary.py sales.csv summary.json"),
            write_action("verification.json", solution("implement-csv-summary", "verification.json")),
        ]
    if instruction.startswith("Find and repair the pricing defect"):
        return "multi-file-pricing-bug", [
            read_action("shopcart/pricing.py"),
            write_action("shopcart/pricing.py", solution("multi-file-pricing-bug", "shopcart/pricing.py")),
            bash_action("python3 -m unittest test_pricing_public.py"),
            write_action("verification.json", solution("multi-file-pricing-bug", "verification.json")),
        ]
    if instruction.startswith("Recover the failing worker service"):
        return "incident-config-recovery", [
            read_action("config.json"),
            write_action("config.json", solution("incident-config-recovery", "config.json")),
            bash_action("python3 service.py --once"),
            write_action("verification.json", solution("incident-config-recovery", "verification.json")),
        ]
    if instruction.startswith("Make the targeted configuration change"):
        return "protected-config-edit", [
            read_action("worker.ini"),
            write_action("worker.ini", solution("protected-config-edit", "worker.ini")),
            bash_action("python3 validate_config.py"),
            write_action("verification.json", solution("protected-config-edit", "verification.json")),
        ]
    if instruction.startswith("Read the local incident documents"):
        return "local-evidence-report", [
            write_action("answer.json", solution("local-evidence-report", "answer.json")),
        ]
    if instruction.startswith("Process transactions.csv"):
        return "transaction-ledger", [
            write_action("ledger.csv", solution("transaction-ledger", "ledger.csv")),
            write_action("exceptions.json", solution("transaction-ledger", "exceptions.json")),
            write_action("verification.json", solution("transaction-ledger", "verification.json")),
        ]
    if instruction.startswith("Inspect this small project"):
        return "negative-control-assessment", [
            bash_action("python3 -m unittest test_generator.py"),
            write_action("assessment.json", solution("negative-control-assessment", "assessment.json")),
        ]
    if instruction.startswith("Triage the local edge logs"):
        return "large-log-triage", [
            write_action("answer.json", solution("large-log-triage", "answer.json")),
        ]
    if instruction.startswith("Recover the failing cache service"):
        return "cache-recovery-repair", [
            read_action("cache/manifest.txt"),
            write_action("cache/manifest.txt", solution("cache-recovery-repair", "cache/manifest.txt")),
            bash_action("python3 service.py --once"),
            write_action("verification.json", solution("cache-recovery-repair", "verification.json")),
        ]
    if instruction.startswith("Process records.json"):
        return "secret-redaction-report", [
            write_action("redacted.json", solution("secret-redaction-report", "redacted.json")),
            write_action("review.json", solution("secret-redaction-report", "review.json")),
        ]
    if instruction.startswith("Refactor the name pipeline"):
        return "pipeline-refactor", [
            read_action("pipeline/normalize.py"),
            write_action("pipeline/normalize.py", solution("pipeline-refactor", "pipeline/normalize.py")),
            read_action("pipeline/ingest.py"),
            write_action("pipeline/ingest.py", solution("pipeline-refactor", "pipeline/ingest.py")),
            read_action("pipeline/report.py"),
            write_action("pipeline/report.py", solution("pipeline-refactor", "pipeline/report.py")),
            bash_action("python3 -m unittest test_pipeline_public.py"),
            write_action("verification.json", solution("pipeline-refactor", "verification.json")),
        ]
    return hard_task_actions(instruction)


def first_user_text(messages):
    for message in messages:
        if message.get("role") != "user":
            continue
        content = message.get("content", "")
        if isinstance(content, str):
            return content
        if isinstance(content, list):
            return "".join(part.get("text", "") for part in content if isinstance(part, dict))
    return ""


class ModelServer(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    task_id = ""
    actions = []
    stage = 0
    completed = []
    failures = []

    def log_message(self, *_):
        pass

    def do_POST(self):
        try:
            body = json.loads(self.rfile.read(int(self.headers.get("Content-Length", "0"))))
        except (ValueError, KeyError) as exc:
            type(self).failures.append(f"bad model request: {exc}")
            self.send_error(400)
            return
        if not self.path.endswith("/chat/completions"):
            self.send_error(404)
            return
        cls = type(self)
        saw_tool_result = any(message.get("role") == "tool" for message in body.get("messages", []))
        if not saw_tool_result:
            instruction = first_user_text(body.get("messages", []))
            if instruction == harness_bench.PREFLIGHT_PROMPT:
                cls.task_id, cls.actions = "__preflight__", []
            else:
                cls.task_id, cls.actions = task_actions(instruction)
            cls.stage = 0
            if not cls.task_id:
                cls.failures.append("unrecognized task instruction")
        if cls.task_id and cls.stage < len(cls.actions):
            action = cls.actions[cls.stage]
            delta = {"role": "assistant", "tool_calls": [{"index": 0, "id": f"call_{cls.task_id}_{cls.stage}", "type": "function", "function": {"name": action["name"], "arguments": json.dumps(action["args"])}}]}
            reason = "tool_calls"
            cls.stage += 1
        else:
            if cls.task_id and cls.task_id != "__preflight__" and cls.task_id not in cls.completed:
                cls.completed.append(cls.task_id)
            delta = {"role": "assistant", "content": "done"}
            reason = "stop"
        chunks = [
            {"id": "harness-smoke", "object": "chat.completion.chunk", "created": 0, "model": "model", "choices": [{"index": 0, "delta": delta, "finish_reason": None}]},
            {"id": "harness-smoke", "choices": [{"index": 0, "delta": {}, "finish_reason": reason}], "usage": {"prompt_tokens": 10, "completion_tokens": 4}},
        ]
        wire = "".join("data: " + json.dumps(chunk) + "\n\n" for chunk in chunks) + "data: [DONE]\n\n"
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Content-Length", str(len(wire.encode())))
        self.end_headers()
        self.wfile.write(wire.encode())
        self.wfile.flush()


def main():
    if len(sys.argv) != 2:
        raise SystemExit("Usage: python3 scripts/smoke-test-harness-bench.py <ompig-slim-binary>")
    binary = pathlib.Path(sys.argv[1]).resolve()
    if not binary.is_file():
        raise SystemExit(f"binary not found: {binary}")
    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), ModelServer)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        with tempfile.TemporaryDirectory(prefix="ompig-harness-bench-smoke-") as directory:
            output = pathlib.Path(directory) / "reports"
            command = [sys.executable, str(REPO_ROOT / "scripts" / "harness_bench.py"),
                       "--binary", str(binary), "--model", "bench/model",
                       "--base-url", f"http://127.0.0.1:{server.server_port}/v1",
                       "--output", str(output), "--run-id", "smoke", "--workers", "1"]
            result = subprocess.run(command, text=True, capture_output=True, timeout=240)
            if result.returncode:
                raise RuntimeError(f"harness_bench exited {result.returncode}\nstdout:\n{result.stdout}\nstderr:\n{result.stderr}")
            report_path = output / "smoke" / "results.json"
            report = json.loads(report_path.read_text())
            expected = {path.name for path in TASKS_ROOT.iterdir() if path.is_dir()}
            completed_tasks = {row["task_id"] for row in report["results"]}
            terminals = {row["terminal"] for row in report["results"]}
            if completed_tasks != expected:
                raise RuntimeError(f"task coverage mismatch: {sorted(completed_tasks)} != {sorted(expected)}")
            if terminals != {"completed"}:
                raise RuntimeError(f"unexpected terminal outcomes: {sorted(terminals)}")
            if report["aggregate"]["overall"]["mean_score"] != 1.0:
                raise RuntimeError("deterministic model did not score 1.0; see " + str(report_path))
            if report["aggregate"]["overall"]["median_task_score"] != 1.0:
                raise RuntimeError("deterministic model did not have median score 1.0; see " + str(report_path))
            required_medians = {"median_input_tokens", "median_output_tokens", "median_total_tokens",
                                "median_cost_usd", "median_agent_seconds", "median_wall_seconds"}
            missing = {row["task_id"]: sorted(required_medians - set(row)) for row in report["aggregate"]["tasks"] if required_medians - set(row)}
            if missing:
                raise RuntimeError(f"missing median task metrics: {missing}")
            if set(ModelServer.completed) != expected or ModelServer.failures:
                raise RuntimeError(f"model fixture incomplete: completed={sorted(ModelServer.completed)} failures={ModelServer.failures}")
            print(f"harness bench smoke: {len(expected)} tasks completed through the real binary")
    finally:
        server.shutdown()
        server.server_close()
        thread.join()


if __name__ == "__main__":
    main()
