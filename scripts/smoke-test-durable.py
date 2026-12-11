#!/usr/bin/env python3
"""Exercise the shipped durable CLI with a loopback model and killed processes.

All configuration, database files and workspaces are temporary. No external
credentials, inference services, or Kubernetes cluster are required.
"""

import argparse
import json
import os
from pathlib import Path
import queue
import signal
import subprocess
import sys
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


WORKER_SELECTION = ["--extension", "nightshift-worker@1"]


def stream(w, delta, finish):
    w.send_response(200)
    w.send_header("Content-Type", "text/event-stream")
    w.end_headers()
    chunk = {"choices": [{"index": 0, "delta": delta, "finish_reason": None}]}
    stop = {"choices": [{"index": 0, "delta": {}, "finish_reason": finish}]}
    w.wfile.write(("data: " + json.dumps(chunk) + "\n\ndata: " + json.dumps(stop) +
                   "\n\ndata: [DONE]\n\n").encode())


def answer(w, text):
    stream(w, {"role": "assistant", "content": text}, "stop")


def tool_call(w, name, arguments):
    stream(w, {"role": "assistant", "tool_calls": [{
        "index": 0, "id": "fixture-call", "type": "function",
        "function": {"name": name, "arguments": json.dumps(arguments)}}]}, "tool_calls")


def request_text(body):
    texts = []
    for message in body["messages"]:
        content = message.get("content")
        if isinstance(content, str):
            texts.append(content)
        elif isinstance(content, list):
            texts.extend(part.get("text", "") for part in content)
    return "\n".join(texts)


def crash(binary):
    """Kill during a model call, resume, and prove completed admission deduplication."""
    reached = threading.Event()
    release = threading.Event()
    calls = []

    class Handler(BaseHTTPRequestHandler):
        """Implement only the OpenAI streaming endpoint used by the fixture model."""

        def log_message(self, *_):
            """Keep successful smoke output deterministic and free of HTTP logs."""

        def do_POST(self):
            """Hold the first request at the crash point and answer its recovery."""
            body = self.rfile.read(int(self.headers["Content-Length"]))
            calls.append(json.loads(body))
            if len(calls) == 1:
                reached.set()
                release.wait(30)
                return
            answer(self, "Recovered workdesk")

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        with tempfile.TemporaryDirectory(prefix="ompig-durable-") as directory:
            root = Path(directory)
            profile, workspace, state = root / "profile", root / "repo", root / "state"
            profile.mkdir()
            workspace.mkdir()
            (workspace / "preserved.txt").write_text("uncommitted work\n")
            (profile / "models.json").write_text(json.dumps({"providers": {"desk-fixture": {
                "api": "openai-completions",
                "baseUrl": f"http://127.0.0.1:{server.server_port}/v1",
                "apiKey": "fixture-key",
                "models": [{"id": "fixture", "name": "fixture", "contextWindow": 128000, "maxTokens": 1024}],
            }}}))
            env = {**os.environ, "PIG_HOME": str(root / "home"),
                   "OMPIG_SLIM_CODING_AGENT_DIR": str(profile), "PI_OFFLINE": "1"}
            # Do not inherit a live broker connection or bootstrap secret.
            for key in list(env):
                if key.startswith("OMPIG_BROKER_"):
                    del env[key]
            command = [binary, "durable", "run", "--state", str(state), "--cwd", str(workspace),
                       "--model", "desk-fixture/fixture", "--request-id", "smoke-1", "Finish the work"]
            with subprocess.Popen(command, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE) as process:
                try:
                    assert reached.wait(20), "workdesk never reached model request"
                    process.send_signal(signal.SIGKILL)
                    process.communicate(timeout=10)
                finally:
                    release.set()
                    if process.poll() is None:
                        process.kill()
                        process.communicate(timeout=10)
            for args in ([binary, "durable", "resume", "--state", str(state)], command,
                         [binary, "durable", "status", "--state", str(state)]):
                result = subprocess.run(args, env=env, capture_output=True, text=True, timeout=25)
                assert result.returncode == 0, result.stderr
                receipt = json.loads(result.stdout)
                assert receipt["status"] == "done", receipt
                assert receipt["answer"] == "Recovered workdesk", receipt
            assert len(calls) == 2, f"duplicate work: {len(calls)} requests"
            for call in calls:
                text = request_text(call)
                assert "Selected provider: desk-fixture\nSelected model: fixture" in text, call
                tools = {tool["function"]["name"] for tool in call["tools"]}
                assert {"ask_lead", "update_progress"}.isdisjoint(tools), tools
                assert "ompig_progress" not in text and "update_progress" not in text, text
                assert "ask_lead" not in text, text
            assert (workspace / "preserved.txt").read_text() == "uncommitted work\n"
    finally:
        release.set()
        server.shutdown()
        server.server_close()
        thread.join()


def compaction(binary, plain, legacy=None):
    published = threading.Event()
    release = threading.Event()
    calls = []
    constraint = "never repeat a completed mutation"
    summary = ("## Goal\nFinish the work.\n\n## Constraints & Preferences\n- (none)\n\n"
               "## Progress\n### Done\n- [x] everything the assignment asked for\n\n"
               "## Next Steps\n1. Report completion\n")
    steps = {"progress": False, "wrote": False, "held": False, "implemented": False, "checked": False}
    fillers = []

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            """Keep successful smoke output deterministic and free of HTTP logs."""

        def do_POST(self):
            body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            calls.append(body)
            text = request_text(body)
            if "context summarization assistant" in text:
                answer(self, summary)
                return
            assert text.count("<ompig_progress>") <= 1, "duplicate progress sections"
            if not steps["progress"]:
                steps["progress"] = True
                tool_call(self, "update_progress", {
                    "criteria": ["counter.txt holds one mark", "result.txt holds fixed"], "completedWork": [],
                    "currentStep": "write counter.txt", "constraints": [constraint],
                    "decisions": [], "blockers": ["result.txt is not implemented"],
                    "nextAction": "implement result.txt then check both files"})
                return
            if not steps["wrote"]:
                steps["wrote"] = True
                tool_call(self, "bash", {"command": "printf x >> counter.txt"})
                return
            if "<summary>" in text:
                assert constraint in text, "the committed constraint left the model context"
                assert '"revision":1' in text, "the committed checkpoint left the model context"
                if not steps["held"]:
                    steps["held"] = True
                    published.set()
                    release.wait(60)
                    return
                if not steps["implemented"]:
                    steps["implemented"] = True
                    tool_call(self, "write", {"path": "result.txt", "content": "fixed\n"})
                    return
                if not steps["checked"]:
                    steps["checked"] = True
                    tool_call(self, "bash", {"command": 'test "$(cat counter.txt)" = x && '
                                            'test "$(cat result.txt)" = fixed && printf checked > checked.txt'})
                    return
                answer(self, "result.txt holds fixed")
                return
            fillers.append(len(text))
            tool_call(self, "bash", {"command":
                                     'for ((i=0;i<1200;i++)); do echo "filler %d line $i '
                                     'padding padding padding padding padding"; done' % len(fillers)})

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        with tempfile.TemporaryDirectory(prefix="ompig-durable-") as directory:
            root = Path(directory)
            profile, workspace, state = root / "profile", root / "repo", root / "state"
            profile.mkdir()
            workspace.mkdir()
            (profile / "models.json").write_text(json.dumps({"providers": {"desk-fixture": {
                "api": "openai-completions",
                "baseUrl": f"http://127.0.0.1:{server.server_port}/v1",
                "apiKey": "fixture-key",
                "models": [{"id": "fixture", "name": "fixture", "contextWindow": 64000, "maxTokens": 1024}],
            }}}))
            env = {**os.environ, "PIG_HOME": str(root / "home"),
                   "OMPIG_SLIM_CODING_AGENT_DIR": str(profile), "PI_OFFLINE": "1"}
            for key in list(env):
                if key.startswith("OMPIG_BROKER_"):
                    del env[key]
            selection = [] if legacy else WORKER_SELECTION
            command = [legacy or binary, "durable", "run", *selection,
                       "--state", str(state), "--cwd", str(workspace),
                       "--model", "desk-fixture/fixture", "--request-id", "compact-1",
                       "Create counter.txt with one x, implement result.txt containing fixed, and check both files. "
                       "Never repeat a completed mutation."]
            with subprocess.Popen(command, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE) as process:
                try:
                    assert published.wait(90), "no request carried the committed summary"
                    assert fillers, "the fixture never crossed the compaction threshold"
                    process.send_signal(signal.SIGKILL)
                    process.communicate(timeout=10)
                finally:
                    release.set()
                    if process.poll() is None:
                        process.kill()
                        process.communicate(timeout=10)
            if legacy:
                before = subprocess.check_output([binary, "durable", "status", *WORKER_SELECTION,
                                                  "--state", str(state)], env=env, text=True, timeout=15)
                assert json.loads(before)["progress"]["checkpoint"]["revision"] == 1, before
                subprocess.run([binary, "durable", "enable", *WORKER_SELECTION, "--state", str(state)],
                               env=env, check=True, timeout=15)
            unavailable = subprocess.run([plain, "durable", "resume", "--state", str(state)],
                                         env=env, capture_output=True, text=True, timeout=15)
            assert unavailable.returncode != 0 and "nightshift-worker@1" in unavailable.stderr, unavailable
            result = subprocess.run([binary, "durable", "resume", "--state", str(state)],
                                    env=env, capture_output=True, text=True, timeout=60)
            assert result.returncode == 0, result.stderr
            receipt = json.loads(result.stdout)
            assert receipt["status"] == "done", receipt
            assert receipt["answer"] == "result.txt holds fixed", receipt
            assert receipt["progress"]["checkpoint"]["constraints"] == [constraint], receipt
            assert (workspace / "counter.txt").read_text() == "x", "the mutation ran twice or not at all"
            assert (workspace / "result.txt").read_text() == "fixed\n", "remaining implementation was lost"
            assert (workspace / "checked.txt").read_text() == "checked", "remaining checks did not pass"
            final = request_text(calls[-1])
            assert "<summary>" in final, "the committed summary left the context"
            assert constraint in final, "the resumed request dropped the constraint"
            assert final.count("<ompig_progress>") == 1, "duplicate progress sections"
            assert "only a later update_progress commit replaces this revision" in final.lower()
            assert "reopen work this revision supersedes" in final
            assert "promote completed work to verified acceptance" in final
            print("durable CLI: compaction, SIGKILL resume and committed progress passed")
    finally:
        release.set()
        server.shutdown()
        server.server_close()
        thread.join()


def resident(binary):
    """Run resident multi-turn mode, replay seqs, SIGKILL mid-turn, and resume cleanly."""
    crash_reached = threading.Event()
    crash_release = threading.Event()
    calls_lock = threading.Lock()
    calls = []
    crash_armed = threading.Event()
    crashed_once = threading.Event()

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            """Keep successful smoke output deterministic and free of HTTP logs."""

        def do_POST(self):
            body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            with calls_lock:
                calls.append(body)
                call_num = len(calls)
            if crash_armed.is_set() and not crashed_once.is_set():
                crashed_once.set()
                crash_reached.set()
                crash_release.wait(30)
                return
            answer(self, f"resident-reply-{call_num}")

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        with tempfile.TemporaryDirectory(prefix="ompig-durable-resident-") as directory:
            root = Path(directory)
            profile, workspace, state = root / "profile", root / "repo", root / "state"
            profile.mkdir()
            workspace.mkdir()
            (profile / "models.json").write_text(json.dumps({"providers": {"desk-fixture": {
                "api": "openai-completions",
                "baseUrl": f"http://127.0.0.1:{server.server_port}/v1",
                "apiKey": "fixture-key",
                "models": [{"id": "fixture", "name": "fixture", "contextWindow": 128000, "maxTokens": 1024}],
            }}}))
            env = {**os.environ, "PIG_HOME": str(root / "home"),
                   "OMPIG_SLIM_CODING_AGENT_DIR": str(profile), "PI_OFFLINE": "1"}
            for key in list(env):
                if key.startswith("OMPIG_BROKER_"):
                    del env[key]

            events_file = state / "events.jsonl"
            control_file = state / "control.jsonl"

            def read_status():
                res = subprocess.run([binary, "durable", "status", "--state", str(state)],
                                     env=env, capture_output=True, text=True, timeout=15)
                assert res.returncode == 0, res.stderr
                return json.loads(res.stdout)

            def append_control(payload):
                with control_file.open("a", encoding="utf-8") as handle:
                    handle.write(json.dumps(payload) + "\n")
                    handle.flush()

            def receipt_queue(proc):
                lines = queue.Queue()

                def pump():
                    for line in proc.stdout:
                        lines.put(line)
                    lines.put("")

                threading.Thread(target=pump, daemon=True).start()
                return lines

            def read_receipt_line(proc, lines):
                try:
                    line = lines.get(timeout=25)
                except queue.Empty:
                    raise AssertionError("worker emitted no receipt within 25s") from None
                assert line, f"worker exited early: {proc.stderr.read()}"
                return json.loads(line)

            run_cmd = [
                binary, "durable", "run", "--resident",
                "--state", str(state), "--cwd", str(workspace),
                "--model", "desk-fixture/fixture", "--request-id", "resident-smoke-1",
                "--events-file", str(events_file),
                "initial-context-BETA",
            ]
            with subprocess.Popen(run_cmd, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True) as proc:
                try:
                    lines = receipt_queue(proc)
                    r1 = read_receipt_line(proc, lines)
                    assert r1["status"] == "done" and r1["turn"] == 1 and r1["waiting"] is True, r1
                    assert r1["question"] == "" and r1["last_seq"] == 0 and r1["events_offset"] > 0, r1

                    st = read_status()
                    assert st["turn"] == 1 and st["waiting"] is True and st["question"] == "", st
                    assert st["last_seq"] == 0 and st["events_offset"] > 0, st

                    # Send 3 messages (turns 2-4), plus a duplicate seq=1 replay.
                    prev_offset = st["events_offset"]
                    append_control({"seq": 1, "id": "m1", "content": "follow-up-1"})
                    r2 = read_receipt_line(proc, lines)
                    assert r2["turn"] == 2 and r2["waiting"] is True and r2["last_seq"] == 1, r2

                    # Duplicate seq=1 must be ignored; seq=2 becomes turn 3.
                    append_control({"seq": 1, "id": "m1-dup", "content": "duplicate-1"})
                    append_control({"seq": 2, "id": "m2", "text": "follow-up-2"})
                    r3 = read_receipt_line(proc, lines)
                    assert r3["turn"] == 3 and r3["waiting"] is True and r3["last_seq"] == 2, r3

                    append_control({"seq": 3, "id": "m3", "content": "follow-up-3"})
                    r4 = read_receipt_line(proc, lines)
                    assert r4["turn"] == 4 and r4["waiting"] is True and r4["last_seq"] == 3, r4

                    st4 = read_status()
                    assert st4["turn"] == 4 and st4["waiting"] is True and st4["last_seq"] == 3, st4
                    assert st4["events_offset"] > prev_offset, (st4["events_offset"], prev_offset)

                    with calls_lock:
                        assert len(calls) == 4, f"expected 4 calls (duplicate seq ran?): {len(calls)}"
                        turn2_ctx = request_text(calls[1])
                        assert "initial-context-BETA" in turn2_ctx and "resident-reply-1" in turn2_ctx, turn2_ctx

                    # Arm crash on turn 5 (seq=4), then SIGKILL mid-turn.
                    crash_armed.set()
                    append_control({"seq": 4, "id": "m4", "content": "crash-mid-turn"})
                    assert crash_reached.wait(20), "resident worker never reached turn 5 model call"
                    proc.send_signal(signal.SIGKILL)
                    proc.wait(timeout=10)
                finally:
                    crash_release.set()
                    if proc.poll() is None:
                        proc.kill()
                        proc.wait(timeout=10)

            crashed = read_status()
            assert crashed["waiting"] is False and crashed["turn"] == 5 and crashed["last_seq"] == 4, crashed

            resume_cmd = [binary, "durable", "resume", "--resident", "--state", str(state)]
            with subprocess.Popen(resume_cmd, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True) as proc:
                try:
                    lines = receipt_queue(proc)
                    r5 = read_receipt_line(proc, lines)
                    assert r5["status"] == "done" and r5["turn"] == 5 and r5["waiting"] is True and r5["last_seq"] == 4, r5

                    append_control({"seq": 5, "id": "m5", "content": "post-resume-turn"})
                    r6 = read_receipt_line(proc, lines)
                    assert r6["status"] == "done" and r6["turn"] == 6 and r6["waiting"] is True and r6["last_seq"] == 5, r6

                    st6 = read_status()
                    assert st6["turn"] == 6 and st6["waiting"] is True and st6["question"] == "", st6
                    assert st6["last_seq"] == 5 and st6["events_offset"] > 0, st6

                    # Clean SIGTERM while waiting exits 0.
                    proc.send_signal(signal.SIGTERM)
                    rc = proc.wait(timeout=10)
                    assert rc == 0, f"expected clean exit on SIGTERM while waiting, got {rc}: {proc.stderr.read()}"
                finally:
                    if proc.poll() is None:
                        proc.kill()
                        proc.wait(timeout=10)

            with calls_lock:
                # 4 turns before crash + 1 crashed turn5 + 1 recovered turn5 + 1 turn6 = 7 calls.
                assert len(calls) == 7, f"expected 7 provider calls, got {len(calls)}"

            # Verify events.jsonl has no duplicate event IDs across turns and SIGKILL resume.
            seen_ids = set()
            inputs = []
            for raw_line in events_file.read_text(encoding="utf-8").splitlines():
                if not raw_line.strip():
                    continue
                ev = json.loads(raw_line)
                ev_id = ev.get("id")
                assert ev_id and ev_id not in seen_ids, f"duplicate or missing event id: {ev}"
                seen_ids.add(ev_id)
                if ev["type"] == "input":
                    inputs.append((ev.get("request_id"), ev["content"]))
            assert len(seen_ids) > 0, "no events written"
            # The file alone says what was sent, in order, once each.
            sent = ["initial-context-BETA", "follow-up-1", "follow-up-2", "follow-up-3",
                    "crash-mid-turn", "post-resume-turn"]
            wanted = [("resident-smoke-1" + (f"/{seq}" if seq else ""), text)
                      for seq, text in enumerate(sent)]
            assert inputs == wanted, f"input events = {inputs}"
            print("durable CLI: resident multi-turn, dedupe, SIGKILL resume and status passed")
    finally:
        crash_release.set()
        server.shutdown()
        server.server_close()
        thread.join()


def asklead(binary, legacy=None):
    """Drive ask_lead through the compiled CLI: question, restart, answer, batch end."""
    calls = []
    counters = {}
    calls_lock = threading.Lock()

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            """Keep successful smoke output deterministic and free of HTTP logs."""

        def do_POST(self):
            body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            key = "batch" if "batch-worker" in request_text(body) else "resident"
            with calls_lock:
                counters[key] = counters.get(key, 0) + 1
                count = counters[key]
                calls.append((key, body))
            if count == 1:
                content = {"choices": [{"index": 0, "delta": {
                    "role": "assistant", "content": "Blocked on the schema."}, "finish_reason": None}]}
                calls_delta = {"choices": [{"index": 0, "delta": {"tool_calls": [{
                    "index": 0, "id": "fixture-call", "type": "function", "function": {
                        "name": "ask_lead",
                        "arguments": json.dumps({"question": "Reuse the users table or add accounts?"})}}]},
                    "finish_reason": None}]}
                stop = {"choices": [{"index": 0, "delta": {}, "finish_reason": "tool_calls"}]}
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream")
                self.end_headers()
                self.wfile.write(("data: " + json.dumps(content) + "\n\ndata: " + json.dumps(calls_delta) +
                                  "\n\ndata: " + json.dumps(stop) + "\n\ndata: [DONE]\n\n").encode())
                return
            answer(self, "Reused the users table.")

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        with tempfile.TemporaryDirectory(prefix="ompig-durable-ask-") as directory:
            root = Path(directory)
            profile, workspace, state = root / "profile", root / "repo", root / "state"
            profile.mkdir()
            workspace.mkdir()
            (profile / "models.json").write_text(json.dumps({"providers": {"desk-fixture": {
                "api": "openai-completions",
                "baseUrl": f"http://127.0.0.1:{server.server_port}/v1",
                "apiKey": "fixture-key",
                "models": [{"id": "fixture", "name": "fixture", "contextWindow": 128000, "maxTokens": 1024}],
            }}}))
            env = {**os.environ, "PIG_HOME": str(root / "home"),
                   "OMPIG_SLIM_CODING_AGENT_DIR": str(profile), "PI_OFFLINE": "1"}
            for key in list(env):
                if key.startswith("OMPIG_BROKER_"):
                    del env[key]

            control_file = state / "control.jsonl"

            def read_status(selection=()):
                res = subprocess.run([binary, "durable", "status", *selection, "--state", str(state)],
                                     env=env, capture_output=True, text=True, timeout=15)
                assert res.returncode == 0, res.stderr
                return json.loads(res.stdout)

            def receipt_queue(proc):
                lines = queue.Queue()

                def pump():
                    for line in proc.stdout:
                        lines.put(line)
                    lines.put("")

                threading.Thread(target=pump, daemon=True).start()
                return lines

            def read_receipt_line(proc, lines):
                try:
                    line = lines.get(timeout=25)
                except queue.Empty:
                    raise AssertionError("worker emitted no receipt within 25s") from None
                assert line, f"worker exited early: {proc.stderr.read()}"
                return json.loads(line)

            run_cmd = [
                legacy or binary, "durable", "run", "--resident", *([] if legacy else WORKER_SELECTION),
                "--state", str(state), "--cwd", str(workspace),
                "--model", "desk-fixture/fixture", "--request-id", "ask-smoke",
                "implement the account schema",
            ]
            with subprocess.Popen(run_cmd, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True) as proc:
                try:
                    r1 = read_receipt_line(proc, receipt_queue(proc))
                    assert r1["status"] == "done" and r1["waiting"] is True, r1
                    assert r1["question"] == "Reuse the users table or add accounts?", r1
                    assert r1["answer"] == "Blocked on the schema.", r1

                    st = read_status(WORKER_SELECTION if legacy else ())
                    assert st["waiting"] is True and st["question"] == r1["question"] and st["turn"] == 1, st
                    proc.kill()
                    proc.wait(timeout=10)
                finally:
                    if proc.poll() is None:
                        proc.kill()
                        proc.wait(timeout=10)

            if legacy:
                subprocess.run([binary, "durable", "enable", *WORKER_SELECTION, "--state", str(state)],
                               env=env, check=True, timeout=15)
            resume_cmd = [binary, "durable", "resume", "--state", str(state)]
            with subprocess.Popen(resume_cmd, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True) as proc:
                try:
                    lines = receipt_queue(proc)
                    resumed = read_receipt_line(proc, lines)
                    assert resumed["question"] == r1["question"] and resumed["turn"] == 1, resumed
                    with control_file.open("a", encoding="utf-8") as handle:
                        handle.write(json.dumps({"seq": 1, "content": "Reuse the users table."}) + "\n")
                        handle.flush()
                    r2 = read_receipt_line(proc, lines)
                    assert r2["status"] == "done" and r2["turn"] == 2 and r2["question"] == "", r2
                    assert r2["waiting"] is True and r2["last_seq"] == 1, r2

                    st2 = read_status()
                    assert st2["question"] == "" and st2["turn"] == 2, st2

                    proc.send_signal(signal.SIGTERM)
                    rc = proc.wait(timeout=10)
                    assert rc == 0, f"expected clean exit on SIGTERM, got {rc}: {proc.stderr.read()}"
                finally:
                    if proc.poll() is None:
                        proc.kill()
                        proc.wait(timeout=10)

            with calls_lock:
                resident_rounds = [body for key, body in calls if key == "resident"]
                assert len(resident_rounds) == 2, f"ask_lead did not end the turn: {len(resident_rounds)} model rounds"
                turn2 = request_text(resident_rounds[1])
                assert "Reuse the users table or add accounts?" in turn2, turn2
                assert "Reuse the users table." in turn2, turn2

            # A batch run ends with status question and exit code zero.
            state_batch = root / "state-batch"
            batch_cmd = [binary, "durable", "run", *WORKER_SELECTION,
                         "--state", str(state_batch), "--cwd", str(workspace),
                         "--model", "desk-fixture/fixture", "--request-id", "ask-batch-smoke",
                         "implement the batch-worker schema"]
            batch = subprocess.run(batch_cmd, env=env, capture_output=True, text=True, timeout=60)
            assert batch.returncode == 0, batch.stderr
            receipt = json.loads(batch.stdout)
            assert receipt["status"] == "question", receipt
            assert receipt["question"] == "Reuse the users table or add accounts?", receipt
            assert receipt["waiting"] is False, receipt
            res = subprocess.run([binary, "durable", "status", "--state", str(state_batch)],
                                 env=env, capture_output=True, text=True, timeout=15)
            assert res.returncode == 0, res.stderr
            assert json.loads(res.stdout)["status"] == "question", res.stdout
            print("durable CLI: ask_lead question, answer and batch status passed")
    finally:
        server.shutdown()
        server.server_close()
        thread.join()


def link(binary, plain):
    """Drive a resident worker over the link: deliver a message, then stop it."""
    finished = threading.Event()
    seen = {"events": {}, "statuses": [], "requests": 0, "turn_two_at": None, "sent_at": None}

    class Model(BaseHTTPRequestHandler):
        def log_message(self, *_):
            """Keep successful smoke output deterministic and free of HTTP logs."""

        def do_POST(self):
            body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            answer(self, "second answer" if "and again" in request_text(body) else "first answer")

    class Controller(BaseHTTPRequestHandler):
        def log_message(self, *_):
            """Keep successful smoke output deterministic and free of HTTP logs."""

        def do_POST(self):
            assert self.headers["Authorization"] == "Bearer fixture-placeholder"
            body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            status = body["status"]
            seen["requests"] += 1
            seen["statuses"].append(status)
            for event in body["events"]:
                seen["events"][event["offset"]] = event
            reply = {"ackedOffset": max(seen["events"], default=0), "messages": [], "stop": False}
            if status.get("waiting") and status.get("turn") == 1 and body["after"] == 0:
                seen["sent_at"] = time.monotonic()
                reply["messages"] = [{"seq": 1, "id": "m-1", "text": "and again"}]
            elif status.get("waiting") and status.get("turn") == 2 and status.get("last_seq") == 1:
                seen["turn_two_at"] = seen["turn_two_at"] or time.monotonic()
                reply["stop"] = True
                finished.set()
            elif not body["events"]:
                finished.wait(5)
            try:
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(json.dumps(reply).encode())
            except (BrokenPipeError, ConnectionResetError):
                pass  # the link abandons a held request when it has news

    servers = [ThreadingHTTPServer(("127.0.0.1", 0), handler) for handler in (Model, Controller)]
    threads = [threading.Thread(target=server.serve_forever, daemon=True) for server in servers]
    for thread in threads:
        thread.start()
    processes = []
    try:
        with tempfile.TemporaryDirectory(prefix="ompig-durable-link-") as directory:
            root = Path(directory)
            profile, workspace, state = root / "profile", root / "repo", root / "state"
            profile.mkdir()
            workspace.mkdir()
            (profile / "models.json").write_text(json.dumps({"providers": {"desk-fixture": {
                "api": "openai-completions",
                "baseUrl": f"http://127.0.0.1:{servers[0].server_port}/v1",
                "apiKey": "fixture-key",
                "models": [{"id": "fixture", "name": "fixture", "contextWindow": 128000, "maxTokens": 1024}],
            }}}))
            (root / "token").write_text("fixture-placeholder\n")
            env = {**os.environ, "PIG_HOME": str(root / "home"),
                   "OMPIG_SLIM_CODING_AGENT_DIR": str(profile), "PI_OFFLINE": "1",
                   "NO_PROXY": "127.0.0.1", "no_proxy": "127.0.0.1"}
            for key in list(env):
                if key.startswith("OMPIG_BROKER_"):
                    del env[key]
            endpoint = f"http://127.0.0.1:{servers[1].server_port}/v1/link/smoke"
            link_args = ["link", "--state", str(state), "--url", endpoint,
                         "--token-file", str(root / "token")]
            no_link = subprocess.run([plain, "durable", *link_args], env=env, capture_output=True,
                                     text=True, timeout=10)
            assert no_link.returncode != 0 and seen["requests"] == 0, no_link
            commands = [
                [binary, "durable", "run", "--resident", *WORKER_SELECTION,
                 "--state", str(state), "--cwd", str(workspace),
                 "--model", "desk-fixture/fixture", "--request-id", "smoke-link",
                 "--events-file", str(state / "events.jsonl"),
                 "--control-file", str(state / "control.jsonl"), "Answer"],
                [binary, *link_args],
            ]
            for command in commands:
                processes.append(subprocess.Popen(command, env=env, stdout=subprocess.DEVNULL,
                                                  stderr=subprocess.PIPE, text=True))
            assert finished.wait(40), f"the second turn never arrived: {seen['statuses'][-3:]}"
            for name, process in zip(("worker", "link"), processes):
                _, errors = process.communicate(timeout=15)
                assert process.returncode == 0, f"{name} exited {process.returncode}: {errors}"
            took = seen["turn_two_at"] - seen["sent_at"]
            assert took < 5, f"the second turn took {took:.1f}s to reach the controller"
            lines = (state / "events.jsonl").read_bytes().splitlines()
            assert len(seen["events"]) == len(lines), (len(seen["events"]), len(lines))
            assert max(seen["events"]) == (state / "events.jsonl").stat().st_size
            print("durable CLI: extension link delivery, committed events, status and stop passed")
    finally:
        finished.set()
        for process in processes:
            if process.poll() is None:
                process.kill()
                process.communicate(timeout=10)
        for server, thread in zip(servers, threads):
            server.shutdown()
            server.server_close()
            thread.join()


def run(binary, worker=None, legacy=None):
    crash(binary)
    print("durable CLI: plain recovery, deduplication, status and tool isolation passed")
    resident(binary)
    version = subprocess.check_output([binary, "--version"], env={**os.environ, "PIG_VERSION_FORMAT": "harness"},
                                      text=True, timeout=10).strip()
    assert version and version[0].isdigit(), version
    if worker:
        compaction(worker, binary)
        if legacy:
            compaction(worker, binary, legacy)
            print("durable CLI: migrated legacy checkpoint and resumed through compaction")
        asklead(worker)
        if legacy:
            asklead(worker, legacy)
            print("durable CLI: migrated and answered a pending legacy question")
        link(worker, binary)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=lambda path: str(Path(path).resolve()))
    parser.add_argument("--worker", type=lambda path: str(Path(path).resolve()))
    parser.add_argument("--legacy", type=lambda path: str(Path(path).resolve()))
    options = parser.parse_args()
    run(options.binary, options.worker, options.legacy)
