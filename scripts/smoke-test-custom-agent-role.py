#!/usr/bin/env python3
"""Exercise custom role visibility, prompts, and the model-hub Shift+S bit."""
import fcntl
import http.server
import json
import os
from pathlib import Path
import pty
import select
import struct
import subprocess
import sys
import tempfile
import termios
import threading
import time

import settings_fixture
from pty_harness import wait_or_kill

PROMPT_SENTINEL = "RESEARCH_ROLE_PROMPT_CONTRACT_7f3a"


class RoleServer(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    failure = ""
    saw_root_prompt = False
    saw_child_prompt = False

    def log_message(self, *_):
        pass

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        cls = type(self)
        messages = body["messages"]
        child = any("<active_agent name=" in str(message.get("content", "")) for message in messages if message["role"] in ("system", "developer"))
        offered = {tool["function"]["name"] for tool in body.get("tools", [])}
        prompt_text = "\n".join(str(message.get("content", "")) for message in messages if message["role"] in ("system", "developer"))
        if child:
            if PROMPT_SENTINEL in prompt_text:
                cls.saw_child_prompt = True
            delta, reason = {"role": "assistant", "content": "CHILD_ROLE_OK"}, "stop"
        else:
            if PROMPT_SENTINEL in prompt_text:
                cls.saw_root_prompt = True
            if "goal" not in offered:
                cls.failure = "goal built-in missing under --no-extensions: " + repr(offered)
            agent = next((tool for tool in body.get("tools", []) if tool["function"]["name"] == "new_subagent"), None)
            roles = (((agent or {}).get("function", {}).get("parameters", {}).get("properties", {}) or {}).get("role", {}) or {}).get("enum", [])
            if "@research" not in roles:
                cls.failure = "research role missing from new_subagent schema: " + repr(roles)
            results = [message for message in messages if message["role"] == "tool"]
            if not results:
                delta, reason = self.tool("new_subagent", {
                    "prompt": "Use the research role contract and finish.",
                    "description": "Custom role prompt proof",
                    "role": "@research",
                    "run_in_background": False,
                })
            elif "CHILD_ROLE_OK" in str(results[-1].get("content", "")):
                delta, reason = {"role": "assistant", "content": "ROOT_ROLE_OK"}, "stop"
            else:
                cls.failure = "child result missing: " + str(results[-1].get("content", ""))
                delta, reason = {"role": "assistant", "content": "ROLE_SMOKE_FAILED"}, "stop"
        chunks = [
            {"id": "role-smoke", "object": "chat.completion.chunk", "created": 0, "model": "role-smoke", "choices": [{"index": 0, "delta": delta, "finish_reason": None}]},
            {"id": "role-smoke", "choices": [{"index": 0, "delta": {}, "finish_reason": reason}], "usage": {"prompt_tokens": 20, "completion_tokens": 5}},
        ]
        wire = "".join("data: " + json.dumps(chunk) + "\n\n" for chunk in chunks) + "data: [DONE]\n\n"
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Content-Length", str(len(wire.encode())))
        self.end_headers()
        self.wfile.write(wire.encode())

    def tool(self, name, args):
        return {"role": "assistant", "tool_calls": [{"index": 0, "id": "call_" + name, "type": "function", "function": {"name": name, "arguments": json.dumps(args)}}]}, "tool_calls"


def write_fixture(root, port, subagent):
    agent = root / "agent"
    agent.mkdir(exist_ok=True)
    prompt = root / "research-system.md"
    prompt.write_text("You are @research. " + PROMPT_SENTINEL + "\nReport findings read-only.\n")
    tag = {"name": "Research", "systemPrompt": str(prompt)}
    if subagent:
        tag["subagent"] = True
    (agent / "models.json").write_text(json.dumps({"providers": {"role-smoke": {
        "api": "openai-completions", "baseUrl": f"http://127.0.0.1:{port}/v1", "apiKey": "local-fixture-only",
        "models": [{"id": "role-smoke"}]}}}))
    (agent / "settings.json").write_text(json.dumps({
        "quietStartup": True, "tuiMode": "regular", "enableInstallTelemetry": False, "extensionsAutoUpgrade": False,
        "modelRoles": {"default": "role-smoke/role-smoke", "research": "role-smoke/role-smoke"},
        "cycleOrder": ["default", "research"],
        "modelTags": {"research": tag}}))
    return agent


def clean_env(root, agent):
    env = {key: value for key, value in os.environ.items() if not key.endswith(("_API_KEY", "_AUTH_TOKEN", "_OAUTH_TOKEN"))}
    env.pop("PIG_CODING_AGENT_DIR", None)
    env.pop("PI_CODING_AGENT_DIR", None)
    env.update(HOME=str(root), PIG_HOME=str(root / "library"), PI_HOME=str(root / "library"), OMPIG_SLIM_CODING_AGENT_DIR=str(agent),
               PI_OFFLINE="1", PI_TELEMETRY="0", PI_SKIP_VERSION_CHECK="1", PIG_STARTUP_TRACE="1", TERM="xterm-256color")
    return env


def reset_role_server():
    RoleServer.failure = ""
    RoleServer.saw_root_prompt = False
    RoleServer.saw_child_prompt = False


def headless_prompt_proof(binary):
    reset_role_server()
    with tempfile.TemporaryDirectory(prefix="omp-custom-role-print-") as directory:
        root = Path(directory)
        (root / ".pi").mkdir()
        (root / ".pi" / "subagents.json").write_text(json.dumps({"enabled": True}))
        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), RoleServer)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            agent = write_fixture(root, server.server_port, subagent=True)
            result = subprocess.run([str(binary), "-ne", "--provider", "role-smoke", "--model", "@research", "--print", "--offline", "--no-context-files", "--no-skills", "--no-prompt-templates", "--no-themes", "Prove the research role."],
                                    cwd=root, env=clean_env(root, agent), stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=45)
            if result.returncode or RoleServer.failure or "ROOT_ROLE_OK" not in result.stdout:
                raise AssertionError(f"exit={result.returncode} failure={RoleServer.failure}\nstdout:\n{result.stdout}\nstderr:\n{result.stderr}")
            if not RoleServer.saw_root_prompt:
                raise AssertionError("root @research turn did not use the configured system prompt")
            if not RoleServer.saw_child_prompt:
                raise AssertionError("spawned @research child did not use the configured system prompt")
            print("custom role schema, root prompt, child prompt, and goal built-in: OK")
        finally:
            server.shutdown()


def read_until(master, process, captured, predicate, label, timeout=15):
    end = time.monotonic() + timeout
    observed = bytearray()
    while time.monotonic() < end:
        if select.select([master], [], [], 0.05)[0]:
            try:
                data = os.read(master, 256)
            except OSError:
                break
            observed.extend(data)
            captured.extend(data)
        if predicate(bytes(observed)):
            return bytes(observed)
        if process.poll() is not None:
            break
    raise AssertionError(f"{label} did not settle; exit={process.poll()}\nterminal tail: {bytes(captured[-3000:])!r}")


def interactive_role_switch_prompt_proof(binary):
    reset_role_server()
    with tempfile.TemporaryDirectory(prefix="omp-custom-role-switch-") as directory:
        root = Path(directory)
        (root / ".pi").mkdir()
        (root / ".pi" / "subagents.json").write_text(json.dumps({"enabled": True}))
        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), RoleServer)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            agent = write_fixture(root, server.server_port, subagent=True)
            env = clean_env(root, agent)
            master, slave = pty.openpty()
            fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 34, 110, 0, 0))
            process = subprocess.Popen([str(binary), "-ne", "--offline", "--model", "@default", "--no-context-files", "--no-skills"],
                                       stdin=slave, stdout=slave, stderr=slave, cwd=root, env=env, start_new_session=True)
            os.close(slave)
            captured = bytearray()
            try:
                read_until(master, process, captured, lambda data: b"interactive-ready" in data, "startup")
                os.write(master, b"\x10")
                read_until(master, process, captured, lambda data: b"@research" in data, "Ctrl+P role switch")
                os.write(master, b"prove switched role prompt\r")
                read_until(master, process, captured, lambda data: b"ROOT_ROLE_OK" in data, "switched role turn", 25)
                if RoleServer.failure:
                    raise AssertionError(RoleServer.failure)
                if not RoleServer.saw_root_prompt:
                    raise AssertionError("interactive root role switch did not use the configured system prompt")
                if not RoleServer.saw_child_prompt:
                    raise AssertionError("child after interactive root role switch did not use the configured system prompt")
                print("interactive Ctrl+P root role prompt and child prompt: OK")
            finally:
                if process.poll() is None:
                    process.terminate()
                wait_or_kill(process, master, 5, captured)
                os.close(master)
        finally:
            server.shutdown()
            server.server_close()
            thread.join()


def model_hub_toggle_proof(binary):
    with tempfile.TemporaryDirectory(prefix="omp-custom-role-tui-") as directory:
        root = Path(directory)
        # The PTY flow only edits settings; the provider is never called, so a
        # loopback port that accepts nothing is sufficient.
        agent = write_fixture(root, 9, subagent=False)
        settings = agent / "settings.json"
        env = clean_env(root, agent)
        master, slave = pty.openpty()
        fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 40, 120, 0, 0))
        process = subprocess.Popen([str(binary), "-ne", "--model", "role-smoke/role-smoke"], stdin=slave, stdout=slave, stderr=slave, cwd=root, env=env, start_new_session=True)
        os.close(slave)
        captured = bytearray()
        try:
            read_until(master, process, captured, lambda data: b"interactive-ready" in data, "startup")
            os.write(master, b"/model\r")
            read_until(master, process, captured, lambda data: b"All models" in data, "model hub")
            os.write(master, b"\x1b[A")
            read_until(master, process, captured, lambda data: b"Model roles" in data or b"DEFAULT" in data, "Roles view")
            os.write(master, b"\x1b[C")
            os.write(master, b"\x1bf")  # chat-role tab
            for _ in range(12):
                os.write(master, b"\x1b[B")
            os.write(master, b"S")
            read_until(master, process, captured, lambda _: settings_fixture.settled_settings(settings).get("modelTags", {}).get("research", {}).get("subagent") is True, "subagent enable persistence")
            os.write(master, b"S")
            read_until(master, process, captured, lambda _: settings_fixture.settled_settings(settings).get("modelTags", {}).get("research", {}).get("subagent") is False, "subagent disable persistence")
            print("model hub Shift+S persistence: OK")
        finally:
            if process.poll() is None:
                process.terminate()
            wait_or_kill(process, master, 5, captured)
            os.close(master)


def main():
    binary = Path(sys.argv[1]).resolve()
    headless_prompt_proof(binary)
    interactive_role_switch_prompt_proof(binary)
    model_hub_toggle_proof(binary)


if __name__ == "__main__":
    main()
