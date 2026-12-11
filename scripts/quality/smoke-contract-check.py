#!/usr/bin/env python3
"""Static contract checks for the Python smoke harnesses.

PTY exit waits must keep draining the master, positive terminal-content checks
must wait for the content itself, and RPC smoke waits that can include extension
loading must allow at least 30 seconds.
"""
import ast
import os
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
RPC_RESPONSE_MINIMUM = 30


def key(node):
    if isinstance(node, ast.Name):
        return node.id
    if isinstance(node, ast.Attribute):
        base = key(node.value)
        return (base + "." if base else "") + node.attr
    return None


def parents(tree):
    result = {}
    for node in ast.walk(tree):
        for child in ast.iter_child_nodes(node):
            result[child] = node
    return result


def constant_value(node, constants):
    if isinstance(node, ast.Constant) and isinstance(node.value, (int, float)):
        return node.value
    if isinstance(node, ast.Name) and node.id in constants:
        return constants[node.id]
    return None


def assignment_targets(node):
    if isinstance(node, ast.Assign):
        return node.targets
    if isinstance(node, ast.AnnAssign):
        return [node.target]
    return []


def popen_variables(tree):
    slave_names = {"slave"}
    for node in ast.walk(tree):
        if not isinstance(node, ast.Assign) or not isinstance(node.value, ast.Call):
            continue
        func = node.value.func
        if not (isinstance(func, ast.Attribute) and func.attr == "openpty"):
            continue
        for target in node.targets:
            if isinstance(target, (ast.Tuple, ast.List)) and len(target.elts) >= 2 and isinstance(target.elts[1], ast.Name):
                slave_names.add(target.elts[1].id)

    pty_processes = set()
    plain_processes = set()
    for node in ast.walk(tree):
        if not isinstance(node, (ast.Assign, ast.AnnAssign)) or not isinstance(node.value, ast.Call):
            continue
        func = node.value.func
        if not (isinstance(func, ast.Attribute) and func.attr == "Popen"):
            continue
        attached = any(
            keyword.arg in {"stdin", "stdout", "stderr"}
            and isinstance(keyword.value, ast.Name)
            and keyword.value.id in slave_names
            for keyword in node.value.keywords
        )
        for target in assignment_targets(node):
            name = key(target)
            if name:
                (pty_processes if attached else plain_processes).add(name)
    return pty_processes, plain_processes


def waitpid_is_blocking_final_wait(node):
    if len(node.args) < 2:
        return True
    flags = node.args[1]
    if isinstance(flags, ast.Constant):
        return flags.value == 0
    return False


def check_pty_waits(path, tree, parent):
    findings = []
    pty_processes, plain_processes = popen_variables(tree)
    suspicious = {"process", "child", "proc", "self.process"}
    for node in ast.walk(tree):
        if not (isinstance(node, ast.Call) and isinstance(node.func, ast.Attribute)):
            continue
        if node.func.attr == "wait":
            receiver = key(node.func.value)
            if receiver in pty_processes or (receiver in suspicious and receiver not in plain_processes):
                findings.append(
                    f"{path}:{node.lineno}: bare {receiver}.wait() on a PTY child; "
                    "use pty_harness.wait_exiting/wait_or_kill so shutdown output keeps draining"
                )
        elif node.func.attr == "waitpid" and waitpid_is_blocking_final_wait(node):
            function = None
            current = node
            while current in parent:
                current = parent[current]
                if isinstance(current, (ast.FunctionDef, ast.AsyncFunctionDef)):
                    function = current
                    break
            if function is not None:
                owns_master = any(
                    isinstance(child, ast.Name) and child.id in {"master", "captured"}
                    for child in ast.walk(function)
                )
                if not owns_master:
                    continue
            findings.append(
                f"{path}:{node.lineno}: blocking os.waitpid final wait on a PTY child; "
                "use pty_harness.wait_pid_exiting so shutdown output keeps draining"
            )
    return findings


def bytearray_names(tree):
    names = set()
    for node in ast.walk(tree):
        if not isinstance(node, ast.Assign):
            continue
        value = node.value
        if not (isinstance(value, ast.Call) and isinstance(value.func, ast.Name) and value.func.id == "bytearray"):
            continue
        for target in node.targets:
            name = key(target)
            if name:
                names.add(name)
    return names


def capture_reference(node, captures):
    if isinstance(node, (ast.Name, ast.Attribute)):
        return key(node) in captures
    if isinstance(node, ast.Subscript):
        return capture_reference(node.value, captures)
    if isinstance(node, ast.Call) and isinstance(node.func, ast.Name) and node.func.id == "bytes" and node.args:
        return capture_reference(node.args[0], captures)
    return False


def positive_capture_membership(node, captures):
    return (
        isinstance(node, ast.Compare)
        and len(node.ops) == 1
        and isinstance(node.ops[0], ast.In)
        and len(node.comparators) == 1
        and capture_reference(node.comparators[0], captures)
    )


def check_capture_waits(path, tree, parent):
    captures = bytearray_names(tree)
    if not captures:
        return []
    findings = []
    for node in ast.walk(tree):
        if not isinstance(node, (ast.Assert, ast.If)) or not positive_capture_membership(node.test, captures):
            continue
        current = node
        inside_loop = False
        function_name = ""
        while current in parent:
            current = parent[current]
            if isinstance(current, ast.While):
                inside_loop = True
            if isinstance(current, (ast.FunctionDef, ast.AsyncFunctionDef)):
                function_name = current.name
                break
        if inside_loop or function_name.startswith(("wait", "until")):
            continue
        findings.append(
            f"{path}:{node.lineno}: point-in-time positive terminal capture check; "
            "wait for the content itself with pty_harness.wait_captured or a wait/until loop"
        )
    return findings


def constants_in(tree):
    constants = {}
    for node in ast.walk(tree):
        if not isinstance(node, ast.Assign) or len(node.targets) != 1 or not isinstance(node.targets[0], ast.Name):
            continue
        if isinstance(node.value, ast.Constant) and isinstance(node.value.value, (int, float)):
            constants[node.targets[0].id] = node.value.value
    return constants


def assigned_string_lists(tree):
    assigned = {}
    for node in ast.walk(tree):
        if not isinstance(node, ast.Assign) or len(node.targets) != 1 or not isinstance(node.targets[0], ast.Name):
            continue
        if isinstance(node.value, (ast.List, ast.Tuple)):
            assigned[node.targets[0].id] = node.value
    return assigned


def string_constants(node, assigned=None, seen=None):
    if isinstance(node, ast.Constant) and isinstance(node.value, str):
        return [node.value]
    if isinstance(node, ast.Name) and assigned and node.id in assigned:
        seen = set() if seen is None else seen
        if node.id in seen:
            return []
        seen.add(node.id)
        return string_constants(assigned[node.id], assigned, seen)
    if isinstance(node, ast.Starred):
        return string_constants(node.value, assigned, seen)
    if isinstance(node, (ast.List, ast.Tuple)):
        values = []
        for child in node.elts:
            values.extend(string_constants(child, assigned, seen))
        return values
    return []


def rpc_processes_can_load_extensions(tree):
    """Classify literal RPC Popen commands conservatively by their own flags."""
    saw_rpc = False
    can_load = False
    assigned = assigned_string_lists(tree)
    for node in ast.walk(tree):
        if not isinstance(node, ast.Call):
            continue
        func = node.func
        if not (isinstance(func, ast.Attribute) and func.attr == "Popen"):
            continue
        if not node.args:
            continue
        flags = string_constants(node.args[0], assigned)
        rpc = ("rpc" in flags and "--mode" in flags) or "--mode=rpc" in flags
        if not rpc:
            continue
        saw_rpc = True
        if "--no-extensions" not in flags and "-ne" not in flags:
            can_load = True
    return saw_rpc, can_load


def rpc_can_load_extensions(source, tree):
    if "--mode" not in source or "rpc" not in source:
        return False
    saw_rpc, can_load = rpc_processes_can_load_extensions(tree)
    if saw_rpc:
        return can_load
    if "--extension" in source:
        return True
    return "--no-extensions" not in source and '"-ne"' not in source and "'-ne'" not in source


def check_rpc_timeouts(path, source, tree):
    if not rpc_can_load_extensions(source, tree):
        return []
    constants = constants_in(tree)
    findings = []

    def value(node):
        return constant_value(node, constants) if node is not None else None

    event_functions = {}
    for node in ast.walk(tree):
        if not isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)):
            continue
        has_queue_wait = any(
            isinstance(child, ast.Call)
            and isinstance(child.func, ast.Attribute)
            and child.func.attr == "get"
            and any(keyword.arg == "timeout" for keyword in child.keywords)
            for child in ast.walk(node)
        )
        if has_queue_wait:
            event_functions[node.name] = node
            names = [arg.arg for arg in node.args.args]
            if "timeout" in names:
                index = names.index("timeout")
                default_offset = len(node.args.args) - len(node.args.defaults)
                if index >= default_offset:
                    timeout = value(node.args.defaults[index - default_offset])
                    if timeout is not None and timeout < RPC_RESPONSE_MINIMUM:
                        findings.append(
                            f"{path}:{node.lineno}: RPC event wait default is {timeout:g}s; "
                            f"use at least {RPC_RESPONSE_MINIMUM}s when extension loading can be included"
                        )

    for node in ast.walk(tree):
        if not isinstance(node, ast.Call):
            continue
        if isinstance(node.func, ast.Attribute) and node.func.attr == "get":
            for keyword in node.keywords:
                if keyword.arg != "timeout":
                    continue
                timeout = value(keyword.value)
                if timeout is not None and timeout < RPC_RESPONSE_MINIMUM:
                    findings.append(
                        f"{path}:{node.lineno}: RPC response/event queue wait is {timeout:g}s; "
                        f"use at least {RPC_RESPONSE_MINIMUM}s when extension loading can be included"
                    )
        name = None
        if isinstance(node.func, ast.Name):
            name = node.func.id
        if name not in event_functions:
            continue
        function = event_functions[name]
        names = [arg.arg for arg in function.args.args]
        if "timeout" not in names:
            continue
        index = names.index("timeout")
        timeout_node = None
        for keyword in node.keywords:
            if keyword.arg == "timeout":
                timeout_node = keyword.value
        if timeout_node is None and len(node.args) > index:
            timeout_node = node.args[index]
        timeout = value(timeout_node)
        if timeout is not None and timeout < RPC_RESPONSE_MINIMUM:
            findings.append(
                f"{path}:{node.lineno}: RPC event wait call uses {timeout:g}s; "
                f"use at least {RPC_RESPONSE_MINIMUM}s when extension loading can be included"
            )
    return findings


def check_source(path, source):
    tree = ast.parse(source)
    parent = parents(tree)
    findings = []
    if "pty.openpty" in source or "pty.fork" in source:
        findings.extend(check_pty_waits(path, tree, parent))
        findings.extend(check_capture_waits(path, tree, parent))
    findings.extend(check_rpc_timeouts(path, source, tree))
    return findings


def check_tree(root=ROOT):
    findings = []
    scripts = os.path.join(root, "scripts")
    for name in sorted(os.listdir(scripts)):
        if not name.endswith(".py"):
            continue
        path = os.path.join(scripts, name)
        with open(path, "r", encoding="utf-8") as handle:
            source = handle.read()
        rel = os.path.relpath(path, root)
        findings.extend(check_source(rel, source))
    return findings


def main():
    findings = check_tree()
    if findings:
        print("smoke-contract-check FAIL:", file=sys.stderr)
        for finding in findings:
            print("  " + finding, file=sys.stderr)
        return 1
    print("smoke-contract-check OK")
    return 0


if __name__ == "__main__":
    sys.exit(main())
