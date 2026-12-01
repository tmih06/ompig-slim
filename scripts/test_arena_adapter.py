#!/usr/bin/env python3
"""Tests for the Arena adapter's deterministic fixture and event accounting."""
import importlib.util
import json
import pathlib
import py_compile
import tempfile
import threading
import unittest
import urllib.request

REPO_ROOT = pathlib.Path(__file__).resolve().parents[1]


def load_module(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


ompig_events = load_module("ompig_events", REPO_ROOT / "benchmarks" / "arena" / "ompig_events.py")
ompig_architecture = load_module("ompig_architecture", REPO_ROOT / "benchmarks" / "arena" / "ompig_architecture.py")
fixture_server = load_module("fixture_server", REPO_ROOT / "benchmarks" / "arena" / "fixture_server.py")


class ArenaAdapterTests(unittest.TestCase):
    def test_adapter_source_is_syntactically_valid_without_harbor_installed(self):
        with tempfile.TemporaryDirectory() as directory:
            py_compile.compile(
                str(REPO_ROOT / "benchmarks" / "arena" / "ompig_harbor_agent.py"),
                cfile=str(pathlib.Path(directory) / "ompig_harbor_agent.pyc"),
                doraise=True,
            )

    def test_adapter_installs_ca_certificates_for_static_binary_tls(self):
        source = (REPO_ROOT / "benchmarks" / "arena" / "ompig_harbor_agent.py").read_text()
        self.assertIn('ensure_system_dependencies(environment, ("ca_certificates",))', source)

    def test_adapter_rejects_architecture_mismatched_binary(self):
        source = (REPO_ROOT / "benchmarks" / "arena" / "ompig_harbor_agent.py").read_text()
        self.assertIn("binary_machine and normalized_machine(binary_machine) != container_machine", source)

    def test_elf_machine_and_uname_aliases(self):
        with tempfile.TemporaryDirectory() as directory:
            for machine_id, expected in ((62, "x86_64"), (183, "aarch64")):
                header = bytearray(20)
                header[:4] = b"\x7fELF"
                header[5] = 1
                header[18:20] = machine_id.to_bytes(2, "little")
                path = pathlib.Path(directory) / f"binary-{machine_id}"
                path.write_bytes(header)
                self.assertEqual(ompig_architecture.elf_machine(path), expected)
            non_elf = pathlib.Path(directory) / "script"
            non_elf.write_text("#!/bin/sh\n")
            self.assertIsNone(ompig_architecture.elf_machine(non_elf))
        self.assertEqual(ompig_architecture.normalized_machine("amd64\n"), "x86_64")
        self.assertEqual(ompig_architecture.normalized_machine("arm64"), "aarch64")

    def test_event_summary_counts_whole_prompt_and_final_error(self):
        usage = {"input": 100, "output": 7, "cacheRead": 20, "cacheWrite": 5,
                 "cost": {"total": 0.02}}
        lines = [
            "not-json",
            json.dumps({"type": "message_end", "message": {"role": "user", "usage": {"input": 999}}}),
            json.dumps({"type": "message_end", "message": {"role": "assistant", "stopReason": "error",
                                                           "errorMessage": "quota", "usage": usage}}),
        ]
        summary = ompig_events.summarize_events(lines)
        self.assertEqual(summary["input_tokens"], 125)
        self.assertEqual(summary["output_tokens"], 7)
        self.assertEqual(summary["cache_tokens"], 20)
        self.assertEqual(summary["cost_usd"], 0.02)
        self.assertEqual(summary["final_stop_reason"], "error")
        self.assertEqual(summary["final_error_message"], "quota")

    def test_event_summary_without_cost_leaves_cost_unknown(self):
        lines = [json.dumps({"type": "message_end", "message": {"role": "assistant", "usage": {"input": 1}}})]
        self.assertIsNone(ompig_events.summarize_events(lines)["cost_usd"])

    def test_fixture_emits_one_bash_command_then_stops(self):
        with tempfile.TemporaryDirectory() as directory:
            command_path = pathlib.Path(directory) / "command.txt"
            command_path.write_text("echo fixture-ok\n")
            original_path = fixture_server.COMMAND_PATH
            fixture_server.COMMAND_PATH = command_path
            fixture_server.Handler.sent_action = False
            server = fixture_server.Server(("127.0.0.1", 0), fixture_server.Handler)
            thread = threading.Thread(target=server.serve_forever, daemon=True)
            thread.start()
            try:
                url = f"http://127.0.0.1:{server.server_address[1]}/v1/chat/completions"
                first = self.post(url, {"messages": [{"role": "user", "content": "do it"}]})
                second = self.post(url, {"messages": [{"role": "user", "content": "do it"}, {"role": "tool", "content": "ok"}]})
            finally:
                server.shutdown()
                server.server_close()
                fixture_server.COMMAND_PATH = original_path
        self.assertIn('"name": "bash"', first)
        self.assertIn("echo fixture-ok", first)
        self.assertIn('"finish_reason": "stop"', second)

    @staticmethod
    def post(url, payload):
        request = urllib.request.Request(
            url,
            data=json.dumps(payload).encode(),
            headers={"Content-Type": "application/json"},
            method="POST",
        )
        with urllib.request.urlopen(request, timeout=5) as response:
            return response.read().decode()


if __name__ == "__main__":
    unittest.main()
