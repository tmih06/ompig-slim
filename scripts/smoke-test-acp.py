#!/usr/bin/env python3
"""Drive an ACP harness provider end to end through the built binary.

A scripted ACP agent stands in for a harness CLI through the OMPIG_ACP_OPENCODE
override, with PATH stripped so no real harness is detected. The run proves:
the harness is offered as a provider, its discovered models resolve for
--model, a harness tool call is reported as a pi tool call whose result is the
harness's own output, a follow-up turn reaches the same ACP session, and the
session file records it all.
"""
import json
import os
import pathlib
import subprocess
import sys
import tempfile

AGENT = r'''
import json, sys
sessions = {}
def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n"); sys.stdout.flush()
def update(sid, upd):
    send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": upd}})
pending = {}
for line in sys.stdin:
    msg = json.loads(line)
    method, mid, params = msg.get("method"), msg.get("id"), msg.get("params") or {}
    if method is None:
        pending[mid] = msg.get("result")
        continue
    if method == "initialize":
        send({"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": 1, "agentCapabilities": {"promptCapabilities": {"image": False}}}})
    elif method == "session/new":
        sid = "fake-%d" % (len(sessions) + 1)
        sessions[sid] = 0
        send({"jsonrpc": "2.0", "id": mid, "result": {"sessionId": sid, "configOptions": [
            {"id": "model", "category": "model", "type": "select", "currentValue": "fake-model", "options": [{"value": "fake-model", "name": "Fake Model"}]},
            {"id": "effort", "category": "thought_level", "type": "select", "currentValue": "low", "options": [{"value": "low"}, {"value": "high"}]}]}})
        update(sid, {"sessionUpdate": "usage_update", "used": 0, "size": 50000})
    elif method == "session/set_config_option":
        send({"jsonrpc": "2.0", "id": mid, "result": {}})
    elif method == "session/prompt":
        sid = params["sessionId"]
        sessions[sid] += 1
        text = " ".join(b.get("text", "") for b in params["prompt"])
        if "first prompt" in text and "conversation_history" not in text:
            update(sid, {"sessionUpdate": "tool_call", "toolCallId": "t1", "title": "echo acp-smoke", "kind": "execute", "status": "in_progress", "rawInput": {"command": "echo acp-smoke"}})
            update(sid, {"sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "completed", "content": [{"type": "content", "content": {"type": "text", "text": "acp-smoke-output"}}]})
            update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "FIRST_TURN_DONE"}})
        else:
            update(sid, {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "SECOND_TURN in %s saw: %s" % (sid, text)}})
        update(sid, {"sessionUpdate": "usage_update", "used": 1234, "size": 50000})
        send({"jsonrpc": "2.0", "id": mid, "result": {"stopReason": "end_turn", "usage": {"inputTokens": 100, "outputTokens": 20}}})
    else:
        send({"jsonrpc": "2.0", "id": mid, "result": {}})
'''


def run(binary, env, cwd, *args):
    return subprocess.run([str(binary), *args], cwd=cwd, env=env, stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=120)


def main():
    binary = pathlib.Path(sys.argv[1]).resolve()
    with tempfile.TemporaryDirectory(prefix="ompig-acp-smoke-") as directory:
        root = pathlib.Path(directory)
        agent_dir, work = root / "agent", root / "work"
        agent_dir.mkdir()
        work.mkdir()
        script = root / "fake_acp.py"
        script.write_text(AGENT)
        (agent_dir / "settings.json").write_text(json.dumps({"quietStartup": True, "enableInstallTelemetry": False, "extensionsAutoUpgrade": False}))
        env = {k: v for k, v in os.environ.items() if not k.endswith(("_API_KEY", "_AUTH_TOKEN", "_OAUTH_TOKEN")) and not k.startswith("OMPIG_ACP_")}
        env.update(HOME=str(root), PIG_HOME=str(root / "library"), OMPIG_SLIM_CODING_AGENT_DIR=str(agent_dir), PATH="/usr/bin:/bin",
                   OMPIG_ACP_OPENCODE=f"{sys.executable} -I {script}", PI_TELEMETRY="0", PI_SKIP_VERSION_CHECK="1")

        listed = run(binary, env, work, "--list-models", "acp-")
        rows = [line.split()[:2] for line in listed.stdout.splitlines() if line.startswith("acp-")]
        if rows != [["acp-opencode", "fake-model"]]:
            raise RuntimeError(f"expected only the fake harness model, got {rows}\n{listed.stdout}\n{listed.stderr}")

        first = run(binary, env, work, "--model", "acp-opencode/fake-model", "--mode", "json", "-p", "first prompt")
        events = [json.loads(line) for line in first.stdout.splitlines() if line.startswith("{")]
        assistant = [e["message"] for e in events if e.get("type") == "message_end" and e["message"].get("role") == "assistant"]
        results = [e for e in events if e.get("type") == "tool_execution_end"]
        if len(assistant) != 2 or assistant[0]["stopReason"] != "toolUse" or assistant[0]["content"][-1].get("name") != "Bash":
            raise RuntimeError(f"expected a Bash harness tool call then a final answer: {assistant}\n{first.stderr}")
        if not results or results[0]["result"]["content"][0]["text"] != "acp-smoke-output" or results[0].get("isError"):
            raise RuntimeError(f"tool result was not the harness output: {results}")
        final = assistant[1]
        if final["stopReason"] != "stop" or "FIRST_TURN_DONE" not in json.dumps(final["content"]) or final["usage"]["input"] != 100 or final["provider"] != "acp-opencode":
            raise RuntimeError(f"unexpected final answer: {final}")

        second = run(binary, env, work, "--continue", "--model", "acp-opencode/fake-model", "--mode", "json", "-p", "second prompt")
        if "second prompt" not in second.stdout or "conversation_history" not in second.stdout or "FIRST_TURN_DONE" not in second.stdout:
            raise RuntimeError(f"a resumed session must replay its history into the new harness session:\n{second.stdout[-2000:]}\n{second.stderr}")
        sessions = list(agent_dir.glob("sessions/**/*.jsonl"))
        records = "\n".join(path.read_text() for path in sessions)
        if not sessions or '"provider":"acp-opencode"' not in records or '"toolName":"Bash"' not in records:
            raise RuntimeError("the session file does not record the harness turns")
        cache = json.loads((agent_dir / "acp-models.json").read_text())
        if [m["id"] for m in cache["opencode"]["models"]] != ["fake-model"]:
            raise RuntimeError(f"roster cache = {cache}")
    print("acp smoke OK")


if __name__ == "__main__":
    main()
