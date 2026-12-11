"""Shared primitives for driving a child process attached to a PTY.

The important invariant is that every wait keeps draining the master. A child
can otherwise block on terminal output while the harness waits for it to exit.
"""
import os
import select
import time


def drain_master(master, captured=None, screen=None, duration=0.05):
    """Read PTY output for duration, appending it to captured/screen when given."""
    end = time.monotonic() + duration
    while time.monotonic() < end:
        remaining = end - time.monotonic()
        if not select.select([master], [], [], min(0.05, max(0, remaining)))[0]:
            continue
        try:
            data = os.read(master, 262144)
        except OSError:
            return False
        if not data:
            return False
        if captured is not None:
            captured.extend(data)
        if screen is not None:
            screen.feed(data)
    return True


def wait_captured(process, master, captured, text, timeout=20, screen=None, offset=0):
    """Wait until monotonic captured PTY output contains text, then return it.

    A renderer can split one frame across writes, so frame content may arrive
    before or after the marker another wait matched. Checking the accumulated
    capture avoids both a point-in-time flake and a fresh-read deadlock.
    """
    end = time.monotonic() + timeout
    while text not in captured[offset:] and time.monotonic() < end:
        if not drain_master(master, captured, screen, min(0.05, max(0, end - time.monotonic()))):
            time.sleep(0.01)
    if text not in captured[offset:]:
        raise AssertionError(f"missing {text!r}; exit={process.poll()}; tail={captured[-3000:]!r}")
    return bytes(captured)


def wait_exiting(process, master, timeout, captured=None, screen=None):
    """Wait for process exit while continuously draining its PTY master."""
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        if not drain_master(master, captured, screen, min(0.05, max(0, end - time.monotonic()))):
            time.sleep(0.01)
        if process.poll() is not None:
            return True
    return process.poll() is not None


def wait_pid_exiting(pid, master, timeout, captured=None, screen=None):
    """Wait for a forked child to exit while continuously draining its PTY master.

    Returns (exited, wait status). Unlike subprocess.wait, os.waitpid reaps the
    child directly, so callers must keep the returned status when they need it.
    """
    end = time.monotonic() + timeout
    status = None
    while time.monotonic() < end:
        if not drain_master(master, captured, screen, min(0.05, max(0, end - time.monotonic()))):
            time.sleep(0.01)
        try:
            finished, status = os.waitpid(pid, os.WNOHANG)
        except ChildProcessError:
            return True, None
        if finished == pid:
            return True, status
    return False, status


def wait_or_kill(process, master, timeout, captured=None, screen=None):
    """Wait for an already-signaled PTY child, escalating to kill and draining throughout."""
    if not wait_exiting(process, master, timeout, captured, screen):
        process.kill()
        if not wait_exiting(process, master, timeout, captured, screen):
            raise AssertionError(f"PTY child {process.pid} did not exit after kill")
    return process.returncode
