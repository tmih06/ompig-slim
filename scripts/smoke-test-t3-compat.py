#!/usr/bin/env python3
"""Prove the T3 Code Pi probe contract through the real ompig-slim binary."""

import http.server
import json
import os
from pathlib import Path
import queue
import re
import subprocess
import sys
import tempfile
import threading
import time


# RPC startup includes TypeScript extension loading, which competes with the
# other parallel smoke scenarios on macOS CI. This scenario verifies
# compatibility, not startup latency.
RPC_RESPONSE_TIMEOUT = 30


EXTENSION = r'''
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";
import { writeFileSync } from "node:fs";
import { Type } from "typebox";

export default async function t3CompatProbe(pi: ExtensionAPI) {
  const schema = (Type as any).Unsafe({ type: "object", properties: {} });
  for (const [toolName, exposure, prepare] of [
    ["mcp__t3-code__orchestrator_capabilities", "direct", false],
    ["mcp__t3_code__orchestrator_capabilities", "model-only", true],
  ] as const) {
    pi.registerTool({
      name: toolName,
      label: "orchestrator_capabilities",
      description: "T3 probe tool",
      parameters: schema,
      outputSchema: schema,
      exposure,
      ...(prepare ? { prepareLoadout: () => ({ hiddenDeclarations: [toolName] }) } : {}),
      async execute() { return { content: [], details: {} }; },
    } as any);
  }
  pi.on("tool_call", async (event, ctx) => {
    if (event.toolName !== "bash") return;
    const approved = await ctx.ui.confirm("Allow bash?", JSON.stringify(event.input), { signal: ctx.signal });
    if (!approved) return { block: true, reason: "bash was declined" };
  });
  pi.on("session_start", async () => {
    const before = pi.getAllTools();
    if (!before.some((tool) => tool.name === "mcp__t3_code__orchestrator_capabilities")) {
      throw new Error("T3 probe tool missing before loadout reconciliation");
    }
    const active = pi.getActiveTools();
    pi.setActiveTools([...active, "tool_search"]);
    const after = pi.getAllTools();
    if (!after.some((tool) => tool.name === "mcp__t3_code__orchestrator_capabilities")) {
      throw new Error("T3 probe tool missing after loadout reconciliation");
    }
    if (!pi.getActiveTools().includes("tool_search")) throw new Error("tool_search did not activate");
    writeFileSync(process.env.T3_COMPAT_MARKER!, "ok\n");
  });
}
'''


class FixtureModel(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        text = body.decode("utf-8", errors="replace")
        try:
            payload = json.loads(body)
        except json.JSONDecodeError:
            payload = {}
        tool_text = "\n".join(json.dumps(message.get("content"))
                               for message in payload.get("messages", [])
                               if isinstance(message, dict) and message.get("role") == "tool")

        def tool_call(call_id, command):
            arguments = json.dumps({"command": command})
            delta = {"role": "assistant", "tool_calls": [{"index": 0, "id": call_id, "type": "function",
                                                          "function": {"name": "bash", "arguments": arguments}}]}
            return [
                {"id": "t3-compat", "choices": [{"index": 0, "delta": delta, "finish_reason": None}]},
                {"id": "t3-compat", "choices": [{"index": 0, "delta": {}, "finish_reason": "tool_calls"}],
                 "usage": {"prompt_tokens": 1, "completion_tokens": 1}},
            ]

        if "bash was declined" in tool_text:
            content = "T3_DENIAL_OK"
            chunks = []
        elif "USE_DENIED_BASH_TOOL" in text and "T3_DENIED_PROOF" not in tool_text:
            chunks = tool_call("call_denied", "printf T3_DENIED_PROOF | tee " + self.server.denied_proof_path)
            content = None
        elif "T3_PERMISSION_PROOF" in tool_text:
            content = "T3_PERMISSION_OK"
            chunks = []
        elif "USE_BASH_TOOL" in text:
            chunks = tool_call("call_permission", "printf T3_PERMISSION_PROOF | tee " + self.server.proof_path)
            content = None
        else:
            content = "T3_COMPAT_OK"
            chunks = []
        if not chunks:
            chunks = [
                {"id": "t3-compat", "choices": [{"index": 0, "delta": {"role": "assistant", "content": content}, "finish_reason": None}]},
                {"id": "t3-compat", "choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}],
                 "usage": {"prompt_tokens": 1, "completion_tokens": 1}},
            ]
        wire = ("".join(f"data: {json.dumps(chunk)}\n\n" for chunk in chunks) + "data: [DONE]\n\n").encode()
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Content-Length", str(len(wire)))
        self.end_headers()
        self.wfile.write(wire)


def run_capture(arguments, env, timeout=15):
    return subprocess.run(arguments, env=env, capture_output=True, text=True,
                          timeout=timeout, check=True)


def isolated_env(root):
    agent = root / "agent"
    agent.mkdir()
    env = dict(os.environ, HOME=str(root), PIG_HOME=str(root), PI_HOME=str(root),
               PI_OFFLINE="1", PI_SKIP_VERSION_CHECK="1", PI_TELEMETRY="0")
    for key in list(env):
        if key.startswith("OMPIG_BROKER_") or key.endswith(("_API_KEY", "_AUTH_TOKEN", "_OAUTH_TOKEN")):
            del env[key]
    for key in ("PIG_CODING_AGENT_DIR", "PI_CODING_AGENT_DIR", "OMPIG_SLIM_CODING_AGENT_DIR"):
        env[key] = str(agent)
    return env


def configure_fixture_model(root, port):
    agent = root / "agent"
    (agent / "models.json").write_text(json.dumps({"providers": {"t3-fixture": {
        "api": "openai-completions", "baseUrl": f"http://127.0.0.1:{port}/v1",
        "apiKey": "t3-fixture-only", "models": [{"id": "t3-fixture", "name": "T3 fixture",
                                                 "contextWindow": 128000, "maxTokens": 1024}],
    }}}))
    (agent / "settings.json").write_text(json.dumps({
        "quietStartup": True,
        "enableInstallTelemetry": False,
        "extensionsAutoUpgrade": False,
        "modelRoles": {"default": "t3-fixture/t3-fixture"},
    }))


def check_versions(binary, env):
    plain = run_capture([str(binary), "--version"], env).stdout.strip()
    if re.fullmatch(r"\d+\.\d+\.\d+", plain) is None:
        raise AssertionError(f"plain --version is not Pi's bare semver: {plain!r}")
    if tuple(int(part) for part in plain.split(".")) < (0, 84, 3):
        raise AssertionError(f"Pi-facing version is below T3 Code's floor: {plain}")
    detailed = run_capture([str(binary), "version"], env).stdout.splitlines()
    fields = dict(line.split(": ", 1) for line in detailed[:3] if ": " in line)
    if plain != fields.get("upstream pi"):
        raise AssertionError(f"plain --version {plain!r} != upstream pi {fields.get('upstream pi')!r}")
    harness_env = dict(env, PIG_VERSION_FORMAT="harness")
    harness = run_capture([str(binary), "--version"], harness_env).stdout.strip()
    if harness != fields.get("ompig-slim"):
        raise AssertionError(f"harness --version {harness!r} != ompig-slim {fields.get('ompig-slim')!r}")


def read_matching(process, predicate, label, timeout=RPC_RESPONSE_TIMEOUT, on_record=None):
    deadline = time.monotonic() + timeout
    records = []
    while time.monotonic() < deadline:
        try:
            line = process.rpc_lines.get(timeout=max(0, deadline - time.monotonic()))
        except queue.Empty:
            break
        if line is None:
            break
        try:
            record = json.loads(line)
        except json.JSONDecodeError:
            continue
        records.append(record)
        if on_record is not None:
            on_record(record)
        if predicate(record):
            return record, records
    if process.poll() is None:
        process.kill()
    process.wait(timeout=5)
    stderr = process.stderr.read() if process.stderr else ""
    raise AssertionError(f"no {label}; exit={process.poll()} stderr={stderr[-1000:]}")


def read_response(process, command, timeout=RPC_RESPONSE_TIMEOUT):
    response, _ = read_matching(
        process,
        lambda record: record.get("type") == "response" and record.get("command") == command,
        f"{command} response",
        timeout,
    )
    return response


def request(process, command, fields=None):
    process.stdin.write(json.dumps({"type": command, **(fields or {})}) + "\n")
    process.stdin.flush()
    response = read_response(process, command)
    if not response.get("success"):
        raise AssertionError(f"{command} failed: {response}")
    return response


def prompt(process, message="Prove a T3 turn.", permission_confirmed=None):
    process.stdin.write(json.dumps({"type": "prompt", "id": "t3-prompt", "message": message}) + "\n")
    process.stdin.flush()

    def approve(record):
        if record.get("type") == "extension_ui_request" and record.get("method") == "confirm":
            response = {"type": "extension_ui_response", "id": record["id"], "confirmed": permission_confirmed}
            process.stdin.write(json.dumps(response) + "\n")
            process.stdin.flush()

    end, records = read_matching(process, lambda record: record.get("type") == "agent_settled", "agent_settled", RPC_RESPONSE_TIMEOUT,
                                 on_record=approve if permission_confirmed is not None else None)
    acknowledgements = [record for record in records if record.get("type") == "response"
                        and record.get("command") == "prompt"]
    if not acknowledgements or not acknowledgements[0].get("success"):
        raise AssertionError(f"prompt was not acknowledged successfully: {acknowledgements}")
    events = json.dumps([end, *records])
    if not any(marker in events for marker in ("T3_COMPAT_OK", "T3_PERMISSION_OK", "T3_DENIAL_OK")):
        raise AssertionError(f"the fixture model response did not reach RPC events: {records[-5:]}")
    return records


def rpc_process(binary, env, extra_args, no_session=True):
    session_args = ["--no-session"] if no_session else []
    process = subprocess.Popen([str(binary), "--mode", "rpc", *session_args, "--offline", *extra_args],
                               stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                               text=True, env=env, bufsize=1)
    lines = queue.Queue()

    def pump_stdout():
        for line in process.stdout:
            lines.put(line)
        lines.put(None)

    threading.Thread(target=pump_stdout, daemon=True).start()
    process.rpc_lines = lines
    return process


def check_t3_extension_probe(binary, root, env, proof_path, denied_proof_path):
    extension = root / "t3-probe-extension.ts"
    marker = root / "t3-probe-ok"
    extension.write_text(EXTENSION)
    env = dict(env, T3_COMPAT_MARKER=str(marker))
    process = rpc_process(binary, env, ["--extension", str(extension)])
    try:
        for command in ("get_state", "get_available_models", "get_commands"):
            request(process, command)
        prompt(process)
        records = prompt(process, "USE_BASH_TOOL", permission_confirmed=True)
        if proof_path.read_text() != "T3_PERMISSION_PROOF":
            raise AssertionError("an approved bash tool call did not run")
        records += prompt(process, "USE_DENIED_BASH_TOOL", permission_confirmed=False)
        if denied_proof_path.exists():
            raise AssertionError("a declined bash tool call still ran")
        assistant_ends = [record for record in records if record.get("type") == "message_end"
                          and record.get("message", {}).get("role") == "assistant"]
        outcomes = json.dumps(assistant_ends)
        if "T3_PERMISSION_OK" not in outcomes:
            raise AssertionError(f"the approved bash result did not reach the followup model turn: {assistant_ends[-2:]}")
        if "T3_DENIAL_OK" not in outcomes:
            raise AssertionError(f"the declined bash result did not reach the followup model turn: {assistant_ends[-2:]}")
    finally:
        if process.poll() is None:
            process.kill()
        process.wait(timeout=5)
    if marker.read_text() != "ok\n":
        raise AssertionError("the T3-style session_start loadout reconciliation did not finish")


def check_text_generation_probe(binary, env):
    process = rpc_process(binary, env, ["--no-extensions", "--no-tools"])
    try:
        inventory = request(process, "get_available_models")
        models = inventory.get("data", {}).get("models", [])
        if not any(model.get("provider") == "t3-fixture" and model.get("id") == "t3-fixture" for model in models):
            raise AssertionError(f"fixture model missing from inventory: {inventory}")
        request(process, "set_model", {"provider": "t3-fixture", "modelId": "t3-fixture"})
        prompt(process)
        answer = request(process, "get_last_assistant_text")
        if answer.get("data", {}).get("text") != "T3_COMPAT_OK":
            raise AssertionError(f"last assistant text mismatch: {answer}")
    finally:
        if process.poll() is None:
            process.kill()
        process.wait(timeout=5)


def check_session_resume_probe(binary, env):
    first = rpc_process(binary, env, [], no_session=False)
    try:
        prompt(first)
        state = request(first, "get_state")
        session_file = state.get("data", {}).get("sessionFile")
        if not isinstance(session_file, str) or not Path(session_file).is_file():
            raise AssertionError(f"the first turn did not persist a session file: {state}")
    finally:
        if first.poll() is None:
            first.kill()
        first.wait(timeout=5)

    resumed = rpc_process(binary, env, ["--session", session_file], no_session=False)
    try:
        state = request(resumed, "get_state")
        if state.get("data", {}).get("sessionFile") != session_file:
            raise AssertionError(f"resumed session file mismatch: {state}")
        answer = request(resumed, "get_last_assistant_text")
        if answer.get("data", {}).get("text") != "T3_COMPAT_OK":
            raise AssertionError(f"resumed assistant text mismatch: {answer}")
    finally:
        if resumed.poll() is None:
            resumed.kill()
        resumed.wait(timeout=5)


def main():
    if len(sys.argv) != 2:
        raise SystemExit("Usage: smoke-test-t3-compat.py <ompig-slim-binary>")
    binary = Path(sys.argv[1]).resolve()
    with http.server.ThreadingHTTPServer(("127.0.0.1", 0), FixtureModel) as server:
        thread = threading.Thread(target=server.serve_forever)
        thread.start()
        try:
            with tempfile.TemporaryDirectory(prefix="ompig-t3-compat-") as directory:
                root = Path(directory)
                env = isolated_env(root)
                configure_fixture_model(root, server.server_port)
                proof_path = root / "t3-permission-proof"
                denied_proof_path = root / "t3-denied-proof"
                server.proof_path = str(proof_path)
                server.denied_proof_path = str(denied_proof_path)
                check_versions(binary, env)
                check_t3_extension_probe(binary, root, env, proof_path, denied_proof_path)
                check_text_generation_probe(binary, env)
                check_session_resume_probe(binary, env)
        finally:
            server.shutdown()
            thread.join()
    print("PASS: T3 Code Pi version probe, RPC inventory, extension loadout, approved and declined tool permission, text-generation probe, prompt turn, and session resume")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
