#!/usr/bin/env python3
"""Positive and negative fixtures for smoke-contract-check.py."""
import importlib.util
import os
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
SPEC = importlib.util.spec_from_file_location("smoke_contract_check", os.path.join(HERE, "smoke-contract-check.py"))
checker = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(checker)

PTY_PREFIX = """\
import os
import pty
import subprocess
master, slave = pty.openpty()
process = subprocess.Popen(["child"], stdin=slave, stdout=slave, stderr=slave)
captured = bytearray()
"""

RPC_PREFIX = """\
import queue
import subprocess
process = subprocess.Popen(["agent", "--mode", "rpc"], stdin=subprocess.PIPE, stdout=subprocess.PIPE)
events = queue.Queue()
"""


class PtyExitWaitTest(unittest.TestCase):
    def test_bare_wait_on_pty_child_fails(self):
        findings = checker.check_source("scripts/example.py", PTY_PREFIX + "process.wait(timeout=5)\n")
        self.assertTrue(any("bare process.wait" in finding for finding in findings), findings)

    def test_draining_exit_wait_passes(self):
        source = PTY_PREFIX + "from pty_harness import wait_or_kill\nwait_or_kill(process, master, 5, captured)\n"
        self.assertEqual(checker.check_source("scripts/example.py", source), [])


class ForkedPtyWaitTest(unittest.TestCase):
    def test_blocking_waitpid_final_wait_fails(self):
        source = (
            "import os\nimport pty\n"
            "pid, master = pty.fork()\n"
            "captured = bytearray()\n"
            "os.waitpid(pid, 0)\n"
        )
        findings = checker.check_source("scripts/example.py", source)
        self.assertTrue(any("wait_pid_exiting" in finding for finding in findings), findings)

    def test_nonblocking_waitpid_loop_passes(self):
        source = (
            "import os\nimport pty\n"
            "pid, master = pty.fork()\n"
            "captured = bytearray()\n"
            "os.waitpid(pid, os.WNOHANG)\n"
        )
        self.assertEqual(checker.check_source("scripts/example.py", source), [])


class CaptureWaitTest(unittest.TestCase):
    def test_point_in_time_positive_capture_assert_fails(self):
        findings = checker.check_source("scripts/example.py", PTY_PREFIX + 'assert b"ready" in captured\n')
        self.assertTrue(any("point-in-time" in finding for finding in findings), findings)

    def test_assert_inside_wait_loop_passes(self):
        source = PTY_PREFIX + '''\
def wait_for(token):
    while token not in captured:
        pass
    assert token in captured
'''
        self.assertEqual(checker.check_source("scripts/example.py", source), [])

    def test_negative_assertion_after_settling_passes(self):
        source = PTY_PREFIX + 'assert b"secret" not in captured\n'
        self.assertEqual(checker.check_source("scripts/example.py", source), [])


class RpcTimeoutTest(unittest.TestCase):
    def test_short_queue_wait_fails_when_extensions_can_load(self):
        source = RPC_PREFIX + "event = events.get(timeout=10)\n"
        findings = checker.check_source("scripts/example.py", source)
        self.assertTrue(any("at least 30s" in finding for finding in findings), findings)

    def test_thirty_second_queue_wait_passes(self):
        source = RPC_PREFIX + "event = events.get(timeout=30)\n"
        self.assertEqual(checker.check_source("scripts/example.py", source), [])

    def test_short_read_matching_default_fails(self):
        source = RPC_PREFIX + '''\
def read_matching(timeout=10):
    return events.get(timeout=timeout)
'''
        findings = checker.check_source("scripts/example.py", source)
        self.assertTrue(any("default is 10s" in finding for finding in findings), findings)

    def test_no_extension_rpc_may_use_shorter_post_start_waits(self):
        source = RPC_PREFIX.replace('["agent", "--mode", "rpc"]', '["agent", "--mode", "rpc", "--no-extensions"]')
        source += "event = events.get(timeout=10)\n"
        self.assertEqual(checker.check_source("scripts/example.py", source), [])

    def test_assigned_no_extension_flags_are_per_process_evidence(self):
        source = (
            'import subprocess\n'
            'flags = ["--mode", "rpc", "--no-extensions"]\n'
            'process = subprocess.Popen(["agent", *flags], stdin=subprocess.PIPE)\n'
            'import queue\n'
            'events = queue.Queue()\n'
            'event = events.get(timeout=10)\n'
        )
        self.assertEqual(checker.check_source("scripts/example.py", source), [])

    def test_one_extension_capable_rpc_process_governs_mixed_file(self):
        source = RPC_PREFIX + (
            'other = subprocess.Popen(["agent", "--mode", "rpc", "--no-extensions"], stdin=subprocess.PIPE)\n'
            'event = events.get(timeout=10)\n'
        )
        findings = checker.check_source("scripts/example.py", source)
        self.assertTrue(any("at least 30s" in finding for finding in findings), findings)


if __name__ == "__main__":
    unittest.main(verbosity=2)
