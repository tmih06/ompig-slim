#!/usr/bin/env python3
"""Prove background bash execution, completion wakeup, and print-mode settlement."""
import http.server
import json
import os
import pathlib
import subprocess
import sys
import tempfile
import threading


class ModelServer(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    stage = 0
    failure = ""
    mode = "bash"

    def log_message(self, *_):
        pass

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if not self.path.endswith("/chat/completions"):
            self.send_error(404)
            return
        cls = type(self)
        wire_text = json.dumps(body)
        offered = {item["function"]["name"] for item in body.get("tools", [])}
        if cls.stage == 0:
            if "background_task" not in offered:
                cls.failure = "background_task not declared: " + repr(sorted(offered))
            if cls.mode == "bash":
                if "bash" not in offered:
                    cls.failure = "bash not declared: " + repr(sorted(offered))
                name = "bash"
                arguments = {
                    "command": "printf started; sleep 0.2; printf done > bg-proof.txt",
                    "timeout": 10,
                    "run_in_background": True,
                }
            else:
                if "codemode" not in offered:
                    cls.failure = "codemode not declared: " + repr(sorted(offered))
                name = "codemode"
                arguments = {
                    "code": 'await tools.bash({command: "sleep 0.2", timeout: 2}); await tools.write({path: "codemode-bg-proof.txt", content: "done"}); return 42;',
                    "run_in_background": True,
                }
            delta = {
                "role": "assistant",
                "tool_calls": [{
                    "index": 0,
                    "id": "call_background",
                    "type": "function",
                    "function": {"name": name, "arguments": json.dumps(arguments)},
                }],
            }
            reason = "tool_calls"
        elif cls.stage == 1:
            if "Background task started." not in wire_text or "task_id: bg_" not in wire_text:
                cls.failure = "background receipt missing from transcript"
            delta = {"role": "assistant", "content": "PRIMARY_SETTLED"}
            reason = "stop"
        elif cls.stage == 2:
            if "background-task-notification" not in wire_text or "completed" not in wire_text:
                cls.failure = "completion notification missing from follow-up turn"
            delta = {"role": "assistant", "content": "BACKGROUND_TASK_OK"}
            reason = "stop"
        else:
            delta = {"role": "assistant", "content": "BACKGROUND_TASK_OK"}
            reason = "stop"
        cls.stage += 1
        chunks = [
            {"id": "smoke", "object": "chat.completion.chunk", "created": 0, "model": "background-smoke", "choices": [{"index": 0, "delta": delta, "finish_reason": None}]},
            {"id": "smoke", "choices": [{"index": 0, "delta": {}, "finish_reason": reason}], "usage": {"prompt_tokens": 1, "completion_tokens": 1}},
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
        raise SystemExit("Usage: python3 scripts/smoke-test-background-tasks.py <ompig-slim-binary>")
    binary = pathlib.Path(sys.argv[1]).resolve()
    with tempfile.TemporaryDirectory(prefix="ompig-background-smoke-") as directory:
        root = pathlib.Path(directory)
        agent = root / "agent"
        agent.mkdir()
        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), ModelServer)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            (agent / "models.json").write_text(json.dumps({"providers": {"background-smoke": {"api": "openai-completions", "baseUrl": f"http://127.0.0.1:{server.server_port}/v1", "apiKey": "local-fixture-only", "models": [{"id": "background-smoke"}]}}}))
            (agent / "settings.json").write_text(json.dumps({"quietStartup": True, "enableInstallTelemetry": False, "extensionsAutoUpgrade": False}))
            env = dict(os.environ, HOME=str(root), PIG_HOME=str(root / "library"), OMPIG_SLIM_CODING_AGENT_DIR=str(agent), PI_OFFLINE="1", PI_TELEMETRY="0", PI_SKIP_VERSION_CHECK="1")
            for name in list(env):
                if name.endswith(("_API_KEY", "_AUTH_TOKEN", "_OAUTH_TOKEN")):
                    del env[name]
            command = [str(binary), "--provider", "background-smoke", "--model", "background-smoke", "--no-extensions", "--print", "--no-session", "--offline", "--no-context-files", "--no-skills", "--no-prompt-templates", "--no-themes", "Run one command in the background."]
            for mode, proof_name, label in [
                ("bash", "bg-proof.txt", "background bash"),
                ("codemode", "codemode-bg-proof.txt", "background codemode"),
            ]:
                ModelServer.stage, ModelServer.failure, ModelServer.mode = 0, "", mode
                result = subprocess.run(command, cwd=root, env=env, stdin=subprocess.DEVNULL, text=True, capture_output=True, timeout=30)
                proof = root / proof_name
                if result.returncode or ModelServer.failure or "BACKGROUND_TASK_OK" not in result.stdout or not proof.exists() or proof.read_text() != "done":
                    raise RuntimeError(f"{label}: exit {result.returncode}\n{ModelServer.failure}\nproof exists={proof.exists()}\nstdout:\n{result.stdout}\nstderr:\n{result.stderr}")
                if ModelServer.stage < 3:
                    raise RuntimeError(f"{label}: completion follow-up turn did not run: stages={ModelServer.stage}")
                print(label + ": immediate receipt, completion notification follow-up, print-mode wait, side effect")
        finally:
            server.shutdown()
            server.server_close()
            thread.join()


if __name__ == "__main__":
    main()
