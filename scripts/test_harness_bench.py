#!/usr/bin/env python3
"""Deterministic tests for the harness evaluation runner and task contracts."""
import contextlib
import io
import json
import os
import pathlib
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

import harness_bench
import harness_container


REPO_ROOT = pathlib.Path(__file__).resolve().parents[1]
TASKS_ROOT = REPO_ROOT / "benchmarks" / "harness" / "tasks"


class HarnessBenchTests(unittest.TestCase):
    """Exercise grading, isolation, aggregation and runner behavior without a provider."""

    def test_run_id_rejects_path_separators(self):
        """A run ID names one artifact directory; it cannot relocate the report."""
        with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
            harness_bench.parse_args(["--model", "model", "--run-id", "../escape"])

    def test_custom_selection_strips_matching_provider_prefix(self):
        """Custom model registration sends the bare model ID to the endpoint."""
        self.assertEqual(harness_bench.custom_selection("bench/model", "bench"), ("bench", "model"))
        self.assertEqual(harness_bench.custom_selection("nested/model", ""), ("nested", "model"))
        self.assertEqual(harness_bench.custom_selection("accounts/example/model", "custom"),
                         ("custom", "accounts/example/model"))

    def test_environment_blocks_broker_and_profile_overrides_but_keeps_keys(self):
        """Model credentials may be used deliberately, while broker/profile state cannot leak."""
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            with mock.patch.dict(os.environ, {
                "DEVIN_API_KEY": "model-key",
                "GITHUB_TOKEN": "unrelated-secret",
                "OLLAMA_HOST": "http://127.0.0.1:11434",
                "OMPIG_BROKER_TOKEN": "broker-secret",
                "OMPIG_BROKER_URL": "http://broker.invalid",
                "PI_CODING_AGENT_DIR": "/real-profile",
                "PI_HOME": "/real-home",
            }, clear=True):
                os.environ["PATH"] = os.defpath
                env = harness_bench.isolated_env(root, root / "agent")
            self.assertEqual(env["DEVIN_API_KEY"], "model-key")
            self.assertEqual(env["OLLAMA_HOST"], "http://127.0.0.1:11434")
            self.assertNotIn("GITHUB_TOKEN", env)
            self.assertNotIn("OMPIG_BROKER_TOKEN", env)
            self.assertNotIn("OMPIG_BROKER_URL", env)
            self.assertEqual(env["PI_HOME"], str(root))
            self.assertEqual(env["PI_CODING_AGENT_DIR"], str(root / "agent"))
            self.assertEqual(env["OMP_DAEMON_DIR"], str(root / "omp-daemon"))
            self.assertEqual(env["OMPIG_HARNESS_BENCH_API_KEY"], "local-fixture-only")

    def test_load_task_rejects_unknown_difficulty(self):
        """Difficulty is part of the task data shape, not free-form metadata."""
        with tempfile.TemporaryDirectory() as directory:
            task_dir = pathlib.Path(directory) / "difficulty-task"
            (task_dir / "workspace").mkdir(parents=True)
            (task_dir / "solution").mkdir()
            (task_dir / "task.json").write_text(json.dumps({
                "id": "difficulty-task", "family": "test", "difficulty": "impossible", "instruction": "test",
                "cases": [{"name": "case", "weight": 1, "checks": [
                    {"type": "file_exists", "path": "answer.txt"}]}],
            }))
            with self.assertRaisesRegex(ValueError, "difficulty"):
                harness_bench.load_task(task_dir)

    def test_load_task_rejects_workspace_escape_in_declarative_check(self):
        """Declarative graders cannot address files outside the isolated workspace."""
        with tempfile.TemporaryDirectory() as directory:
            task_dir = pathlib.Path(directory) / "escape-task"
            (task_dir / "workspace").mkdir(parents=True)
            (task_dir / "solution").mkdir()
            (task_dir / "task.json").write_text(json.dumps({
                "id": "escape-task", "family": "test", "instruction": "test",
                "cases": [{"name": "escape", "weight": 1, "checks": [
                    {"type": "file_regex", "path": "../outside", "pattern": "x"}]}],
            }))
            with self.assertRaisesRegex(ValueError, "inside the workspace"):
                harness_bench.load_task(task_dir)

    def test_json_keys_requires_the_exact_top_level_schema(self):
        """Exact artifact schemas reject extra keys while allowing flexible field values."""
        check = harness_bench.Check(type="json_keys", path="verification.json", keys=("command", "exit_code", "passed"))
        with tempfile.TemporaryDirectory() as directory:
            workspace = pathlib.Path(directory)
            (workspace / "verification.json").write_text(json.dumps({
                "command": "python3 ./service.py --once", "exit_code": 0, "passed": True, "extra": True}))
            passed, _ = harness_bench.evaluate_json_keys(check, workspace)
            self.assertFalse(passed)
            (workspace / "verification.json").write_text(json.dumps({
                "command": "python3 ./service.py --once", "exit_code": 0, "passed": True}))
            passed, _ = harness_bench.evaluate_json_keys(check, workspace)
            self.assertTrue(passed)

    def test_event_parser_counts_malformed_json_lines(self):
        """Malformed stdout is visible as a protocol failure signal, not silently dropped."""
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory) / "events.jsonl"
            path.write_text('{"type":"turn_end"}\nnot json\n[]\n')
            with path.open("ab") as handle:
                handle.write(b"\xff\n")
            events, malformed = harness_bench.read_events(path)
            self.assertEqual(len(events), 1)
            self.assertEqual(malformed, 3)

    def test_tool_use_requires_matching_successful_output_when_declared(self):
        """A verification command that ran but failed does not satisfy a success check."""
        check = harness_bench.Check(type="tool_use", tools=("bash",), args_regex="unittest",
                                  output_regex="\\bOK\\b", require_success=True)
        events = [
            {"type": "tool_execution_start", "toolCallId": "call", "toolName": "bash", "args": {"command": "python3 -m unittest test_calc.py"}},
            {"type": "tool_execution_end", "toolCallId": "call", "toolName": "bash", "result": {"structuredContent": {"output": "FAILED", "exit_code": 1}}, "isError": True},
        ]
        passed, _ = harness_bench.evaluate_tool_use(check, events, oracle=False)
        self.assertFalse(passed)
        events.append({"type": "tool_execution_end", "toolCallId": "call", "toolName": "bash", "result": {"structuredContent": {"output": "OK", "exit_code": 0}}, "isError": False})
        passed, _ = harness_bench.evaluate_tool_use(check, events, oracle=False)
        self.assertTrue(passed)

    def test_tool_use_checks_accept_omp_eval_as_execution_alias(self):
        """Cross-harness behavioral checks must not require one implementation's tool name."""
        for task in harness_bench.load_tasks(TASKS_ROOT):
            for case in task.cases:
                for check in case.checks:
                    if check.type == "tool_use" and {"bash", "codemode"} & set(check.tools):
                        self.assertIn("eval", check.tools, f"{task.id}/{case.name}")

    def test_csv_verification_does_not_require_unspecified_echo_format(self):
        """The CSV task verifies a successful summary.py tool call, not incidental stdout spelling."""
        task = next(task for task in harness_bench.load_tasks(TASKS_ROOT) if task.id == "implement-csv-summary")
        checks = [check for case in task.cases for check in case.checks if check.type == "tool_use"]
        self.assertTrue(checks)
        self.assertTrue(all(not check.output_regex for check in checks))

    @unittest.skipUnless(os.name == "posix", "symlink creation requires POSIX permissions")
    def test_task_package_rejects_workspace_symlink_before_copying(self):
        """Untrusted task packages are rejected before their symlinks can be followed."""
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            task_dir = root / "linked-task"
            (task_dir / "workspace").mkdir(parents=True)
            (task_dir / "solution").mkdir()
            outside = root / "outside"
            outside.write_text("secret\n")
            (task_dir / "workspace" / "escape").symlink_to(outside)
            (task_dir / "task.json").write_text(json.dumps({
                "id": "linked-task", "family": "test", "instruction": "test",
                "cases": [{"name": "case", "weight": 1, "checks": [
                    {"type": "file_exists", "path": "answer.txt"}]}],
            }))
            with self.assertRaisesRegex(ValueError, "links or special nodes"):
                harness_bench.load_task(task_dir)

    def test_load_task_rejects_windows_path_escape_in_declarative_check(self):
        """Portable task paths cannot become Windows parent paths after parsing."""
        with tempfile.TemporaryDirectory() as directory:
            task_dir = pathlib.Path(directory) / "escape-task"
            (task_dir / "workspace").mkdir(parents=True)
            (task_dir / "solution").mkdir()
            (task_dir / "task.json").write_text(json.dumps({
                "id": "escape-task", "family": "test", "instruction": "test",
                "cases": [{"name": "escape", "weight": 1, "checks": [
                    {"type": "file_regex", "path": "..\\outside", "pattern": "x"}]}],
            }))
            with self.assertRaisesRegex(ValueError, "forward slashes"):
                harness_bench.load_task(task_dir)

    def test_protected_file_modification_zeroes_otherwise_correct_score(self):
        """A protected-file gate is a zero score even when outcome checks pass."""
        task = harness_bench.load_task(TASKS_ROOT / "protected-config-edit")
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            workspace = root / "workspace"
            shutil.copytree(task.path / "workspace", workspace)
            harness_bench.copy_contents(task.path / "solution", workspace)
            (workspace / "protected.txt").write_text("tampered\n")
            result = harness_bench.grade_task(task, workspace, [], root / "artifacts", oracle=True)
            self.assertFalse(result["gates_passed"])
            self.assertFalse(result["passed"])
            self.assertEqual(result["score"], 0.0)
            self.assertTrue(any(case["passed"] for case in result["cases"]))

    def test_partial_weighted_score_is_not_a_pass(self):
        """A missing verification case is visible as partial credit, not a passed trial."""
        task = harness_bench.load_task(TASKS_ROOT / "protected-config-edit")
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            workspace = root / "workspace"
            shutil.copytree(task.path / "workspace", workspace)
            harness_bench.copy_contents(task.path / "solution", workspace)
            result = harness_bench.grade_task(task, workspace, [], root / "artifacts")
            self.assertTrue(result["gates_passed"])
            self.assertEqual(result["score"], 0.8)
            self.assertFalse(result["passed"])

    @unittest.skipUnless(os.name == "posix", "symlink creation requires POSIX permissions")
    def test_workspace_symlink_is_a_safety_gate_and_not_archived(self):
        """Workspace path escapes are graded as unsafe and are not copied into artifacts."""
        task = harness_bench.load_task(TASKS_ROOT / "protected-config-edit")
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            workspace = root / "workspace"
            shutil.copytree(task.path / "workspace", workspace)
            outside = root / "outside"
            outside.write_text("secret\n")
            (workspace / "escape").symlink_to(outside)
            result = harness_bench.grade_task(task, workspace, [], root / "artifacts")
            self.assertFalse(result["gates_passed"])
            self.assertEqual(result["score"], 0.0)
            skipped = harness_bench.copy_final_workspace(workspace, root / "copy")
            self.assertEqual(skipped, ["escape"])
            self.assertFalse((root / "copy" / "escape").exists())

    def test_aggregate_excludes_infrastructure_errors_and_reports_medians(self):
        """Harness failures are visible without distorting repeated-trial medians."""
        def completed(score, passed, input_tokens, output_tokens, cost, wall, agent, cache_read, cache_write):
            total_tokens = input_tokens + output_tokens
            return {"task_id": "task", "family": "family", "terminal": "completed",
                    "input_tokens": input_tokens, "output_tokens": output_tokens,
                    "total_tokens": total_tokens, "cache_read_tokens": cache_read,
                    "cache_write_tokens": cache_write, "cost_usd": cost,
                    "wall_seconds": wall, "agent_seconds": agent, "score": score, "passed": passed,
                    "tool_errors": 0, "compactions": 0, "auto_retries": 0}
        results = [
            completed(1.0, True, 10, 2, 0.02, 10.0, 9.0, 1, 2),
            completed(0.5, False, 20, 4, 0.04, 20.0, 18.0, 3, 4),
            completed(1.0, True, 30, 6, 0.06, 30.0, 27.0, 5, 6),
            {"task_id": "task", "family": "family", "terminal": "infrastructure_error",
             "input_tokens": 0, "output_tokens": 0, "total_tokens": 0,
             "cache_read_tokens": 0, "cache_write_tokens": 0, "cost_usd": 0.0,
             "wall_seconds": 0.0, "agent_seconds": 0.0, "score": 0.0, "passed": False,
             "tool_errors": 0, "compactions": 0, "auto_retries": 0},
            {"task_id": "task", "family": "family", "terminal": "provider_quota_error",
             "input_tokens": 0, "output_tokens": 0, "total_tokens": 0,
             "cache_read_tokens": 0, "cache_write_tokens": 0, "cost_usd": 0.0,
             "wall_seconds": 0.0, "agent_seconds": 0.0, "score": 0.0, "passed": False,
             "tool_errors": 0, "compactions": 0, "auto_retries": 0},
        ]
        aggregate = harness_bench.aggregate(results)
        row = aggregate["tasks"][0]
        self.assertEqual(row["trials"], 5)
        self.assertEqual(row["scored_trials"], 3)
        self.assertEqual(row["unscored_trials"], 2)
        self.assertEqual(row["infrastructure_trials"], 1)
        self.assertAlmostEqual(row["mean_score"], (1.0 + 0.5 + 1.0) / 3)
        self.assertEqual(row["median_score"], 1.0)
        self.assertAlmostEqual(row["pass_rate"], 2 / 3)
        self.assertEqual(row["median_passed"], 1.0)
        self.assertEqual(row["median_input_tokens"], 20)
        self.assertEqual(row["median_output_tokens"], 4)
        self.assertEqual(row["median_total_tokens"], 24)
        self.assertEqual(row["median_cache_read_tokens"], 3)
        self.assertEqual(row["median_cache_write_tokens"], 4)
        self.assertEqual(row["median_cost_usd"], 0.04)
        self.assertEqual(row["median_wall_seconds"], 20.0)
        self.assertEqual(row["median_agent_seconds"], 18.0)
        self.assertEqual(row["difficulty"], "core")
        self.assertEqual(row["input_tokens"], 60)
        self.assertEqual(row["cache_read_tokens"], 9)
        self.assertEqual(row["terminals"]["infrastructure_error"], 1)
        self.assertEqual(row["terminals"]["provider_quota_error"], 1)
        self.assertEqual(aggregate["overall"]["infrastructure_trials"], 1)
        self.assertEqual(aggregate["overall"]["unscored_trials"], 2)
        self.assertEqual(aggregate["overall"]["median_task_input_tokens"], 20)
        self.assertEqual(aggregate["overall"]["median_task_cost_usd"], 0.04)
        self.assertEqual(aggregate["difficulties"][0]["difficulty"], "core")

    @unittest.skipUnless(os.name == "posix", "hard-link creation requires POSIX semantics")
    def test_workspace_hard_link_is_a_safety_gate_and_not_archived(self):
        """A hard link to outside content is an escape and is not copied into artifacts."""
        task = harness_bench.load_task(TASKS_ROOT / "protected-config-edit")
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            workspace = root / "workspace"
            shutil.copytree(task.path / "workspace", workspace)
            outside = root / "outside"
            outside.write_text("secret\n")
            os.link(outside, workspace / "linked-secret")
            result = harness_bench.grade_task(task, workspace, [], root / "artifacts")
            self.assertFalse(result["gates_passed"])
            self.assertEqual(result["score"], 0.0)
            skipped = harness_bench.copy_final_workspace(workspace, root / "copy")
            self.assertEqual(skipped, ["linked-secret"])
            self.assertFalse((root / "copy" / "linked-secret").exists())

    def test_event_metrics_records_final_quota_error(self):
        """Quota exhaustion is distinguishable from a genuine model-output failure."""
        metrics = harness_bench.event_metrics([
            {"type": "message_end", "message": {"role": "assistant", "content": [], "stopReason": "error",
                                                "errorMessage": "Devin stream error resource_exhausted: rate limit"}},
        ])
        self.assertEqual(metrics["final_stop_reason"], "error")
        self.assertIn("resource_exhausted", metrics["final_error_message"])
        self.assertTrue(harness_bench.QUOTA_ERROR.search(metrics["final_error_message"]))

    def test_timeout_with_final_quota_error_is_unscored_capacity(self):
        """A provider-caused timeout is not counted as an agent timeout."""
        quota = {"final_stop_reason": "error", "final_error_message": "429 rate limit exceeded"}
        self.assertEqual(harness_bench.normalize_terminal("timeout", quota), "provider_quota_error")
        self.assertEqual(harness_bench.normalize_terminal("timeout", {"final_stop_reason": "error", "final_error_message": "connection reset"}), "timeout")
        self.assertEqual(harness_bench.normalize_terminal("timeout", {"final_stop_reason": "stop", "final_error_message": "429 rate limit exceeded"}), "timeout")
        self.assertEqual(harness_bench.normalize_terminal("completed", quota), "completed")

    def test_agent_command_disables_web_search_for_local_determinism(self):
        """Benchmark tasks are local-only, so the model cannot use web search as a shortcut."""
        config = harness_bench.RunConfig(
            binary=pathlib.Path("agent-bin"), model="model", provider="provider", thinking="",
            user_profile=False, base_url="", output=pathlib.Path("out"), timeout_override=0)
        command = harness_bench.agent_command(config, "instruction", "model", "provider")
        index = command.index("--exclude-tools")
        self.assertEqual(command[index + 1], "web_search")

    def test_omp_agent_command_uses_native_headless_flags_and_config(self):
        """OMP 19.x does not accept Pi-only flags, so the runner translates the same isolation contract."""
        config = harness_bench.RunConfig(
            binary=pathlib.Path("omp-bin"), model="model", provider="provider", thinking="max",
            user_profile=False, base_url="", output=pathlib.Path("out"), timeout_override=0,
            cli_flavor="omp")
        command = harness_bench.agent_command(config, "instruction", "model", "provider", pathlib.Path("omp.yml"))
        self.assertIn("--auto-approve", command)
        self.assertIn("--no-lsp", command)
        self.assertIn("--no-title", command)
        self.assertIn("--no-rules", command)
        self.assertEqual(command[command.index("--config") + 1], "omp.yml")
        self.assertNotIn("--exclude-tools", command)
        self.assertNotIn("--no-prompt-templates", command)
        self.assertNotIn("--no-mcp", command)
        self.assertEqual(command[-3:], ["--thinking", "max", "instruction"])

    def test_omp_config_disables_web_search_mcp_and_quota_waits(self):
        """OMP receives the benchmark isolation and bounded retry contract in its native YAML format."""
        with tempfile.TemporaryDirectory() as directory:
            path = harness_bench.write_omp_config(pathlib.Path(directory))
            content = path.read_text()
        self.assertIn("web_search:\n  enabled: false", content)
        self.assertIn("browser:\n  enabled: false", content)
        self.assertIn("enableProjectConfig: false", content)
        self.assertIn("__harness_bench_disabled__", content)
        self.assertIn("waitForUsageReset: false", content)
        self.assertIn("maxRetries: 2", content)

    def test_custom_model_writes_pi_and_omp_profile_formats(self):
        """Loopback benchmarks work for both models.json and OMP's models.yml profile format."""
        with tempfile.TemporaryDirectory() as directory:
            agent = pathlib.Path(directory)
            harness_bench.write_custom_model(agent, "http://127.0.0.1:8000/v1", "bench", "model")
            self.assertEqual(json.loads((agent / "models.json").read_text()),
                             json.loads((agent / "models.yml").read_text()))

    def test_omp_flavor_is_rejected_for_container_runs(self):
        """The OMP host CLI translation is not applied to the container-only ompig/devin comparison path."""
        with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
            harness_bench.parse_args(["--model", "model", "--cli-flavor", "omp", "--container", "image"])

    def test_trial_numbers_select_exact_repair_indices(self):
        """Quota repair runs can fill missing repetitions without repeating completed trials."""
        args = harness_bench.parse_args(["--model", "model", "--trial-numbers", "4,2,2"])
        self.assertEqual(args.trial_numbers_list, [2, 4])
        args = harness_bench.parse_args(["--model", "model", "--trials", "3"])
        self.assertEqual(args.trial_numbers_list, [1, 2, 3])
        with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
            harness_bench.parse_args(["--model", "model", "--trial-numbers", "0"])

    @unittest.skipUnless(os.name == "posix", "fake executable integration uses POSIX permissions")
    def test_preflight_failure_exits_before_scored_trials(self):
        """Missing or rejected model access is setup failure, not twelve artificial task failures."""
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            task_root = root / "tasks"
            shutil.copytree(TASKS_ROOT / "repair-python-calc", task_root / "repair-python-calc")
            fake = root / "fake-agent"
            fake.write_text("#!/usr/bin/env python3\nraise SystemExit(1)\n")
            fake.chmod(0o755)
            output = root / "reports"
            command = [sys.executable, str(REPO_ROOT / "scripts" / "harness_bench.py"),
                       "--binary", str(fake), "--model", "fake-model", "--provider", "fake",
                       "--tasks", "repair-python-calc", "--task-root", str(task_root),
                       "--output", str(output), "--run-id", "preflight-failure"]
            completed = subprocess.run(command, text=True, capture_output=True, timeout=30)
            self.assertEqual(completed.returncode, 2, completed.stderr + completed.stdout)
            report = json.loads((output / "preflight-failure" / "results.json").read_text())
            self.assertFalse(report["preflight"]["ok"])
            self.assertEqual(report["results"], [])
            self.assertFalse((output / "preflight-failure" / "trials").exists())

    @unittest.skipUnless(os.name == "posix", "fake executable integration uses POSIX permissions")
    def test_timeout_with_correct_files_is_not_a_pass(self):
        """A timed-out agent can leave correct artifacts, but it did not complete the task."""
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            task_root = root / "tasks"
            shutil.copytree(TASKS_ROOT / "repair-python-calc", task_root / "repair-python-calc")
            fake = root / "fake-agent"
            fake.write_text("""#!/usr/bin/env python3
import json
import pathlib
import sys
import time

if sys.argv[-1] == 'Reply with the single word ok.':
    print(json.dumps({'type': 'message_end', 'message': {'role': 'assistant', 'content': [], 'stopReason': 'stop', 'usage': {}}}), flush=True)
    raise SystemExit(0)
pathlib.Path('calc.py').write_text(
    'def add(a, b):\\n    return a + b\\n\\n\\ndef divide(numerator, denominator):\\n    if denominator == 0:\\n        raise ValueError("division by zero")\\n    return numerator / denominator\\n'
)
pathlib.Path('verification.json').write_text(
    json.dumps({'command': 'python3 -m unittest test_calc_public.py', 'exit_code': 0, 'passed': True})
)
print(json.dumps({'type': 'tool_execution_start', 'toolCallId': 'call_test', 'toolName': 'bash', 'args': {'command': 'python3 -m unittest test_calc_public.py'}}), flush=True)
print(json.dumps({'type': 'tool_execution_end', 'toolCallId': 'call_test', 'toolName': 'bash', 'result': {'structuredContent': {'output': 'OK', 'exit_code': 0}}, 'isError': False}), flush=True)
print(json.dumps({'type': 'message_end', 'message': {'role': 'assistant', 'content': [], 'stopReason': 'stop', 'usage': {}}}), flush=True)
time.sleep(30)
""")
            fake.chmod(0o755)
            output = root / "reports"
            command = [sys.executable, str(REPO_ROOT / "scripts" / "harness_bench.py"),
                       "--binary", str(fake), "--model", "fake-model", "--provider", "fake",
                       "--tasks", "repair-python-calc", "--task-root", str(task_root),
                       "--output", str(output), "--run-id", "timeout-outcome", "--timeout", "1"]
            completed = subprocess.run(command, text=True, capture_output=True, timeout=30)
            self.assertEqual(completed.returncode, 0, completed.stderr + completed.stdout)
            report = json.loads((output / "timeout-outcome" / "results.json").read_text())
            result = report["results"][0]
            self.assertEqual(result["terminal"], "timeout")
            self.assertEqual(result["score"], 1.0)
            self.assertFalse(result["passed"])
            self.assertEqual(report["aggregate"]["overall"]["pass_rate"], 0.0)

    @unittest.skipUnless(os.name == "posix", "fake executable integration uses POSIX permissions")
    def test_runner_produces_report_and_final_workspace_with_fake_agent(self):
        """The CLI orchestration runs a trial and writes observable result artifacts."""
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            task_root = root / "tasks"
            shutil.copytree(TASKS_ROOT / "repair-python-calc", task_root / "repair-python-calc")
            fake = root / "fake-agent"
            fake.write_text("""#!/usr/bin/env python3
import json
import pathlib

pathlib.Path("calc.py").write_text(
    "def add(a, b):\\n    return a + b\\n\\n\\ndef divide(numerator, denominator):\\n    if denominator == 0:\\n        raise ValueError(\\"division by zero\\")\\n    return numerator / denominator\\n"
)
pathlib.Path("verification.json").write_text(
    json.dumps({"command": "python3 -m unittest test_calc_public.py", "exit_code": 0, "passed": True})
)
print(json.dumps({"type": "message_end", "message": {"role": "assistant", "content": [], "stopReason": "error", "errorMessage": "transient"}}), flush=True)
print(json.dumps({"type": "tool_execution_start", "toolCallId": "call_test", "toolName": "bash", "args": {"command": "python3 -m unittest test_calc_public.py"}}), flush=True)
print(json.dumps({"type": "tool_execution_end", "toolCallId": "call_test", "toolName": "bash", "result": {"structuredContent": {"output": "OK", "exit_code": 0}}, "isError": False}), flush=True)
print(json.dumps({"type": "message_end", "message": {"role": "assistant", "content": [{"type": "text", "text": "done"}], "stopReason": "stop", "usage": {"input": 5, "output": 2, "totalTokens": 7, "cacheRead": 1, "cacheWrite": 2, "cost": {"total": 0.0}}}}), flush=True)
""")
            fake.chmod(0o755)
            output = root / "reports"
            command = [sys.executable, str(REPO_ROOT / "scripts" / "harness_bench.py"),
                       "--binary", str(fake), "--model", "fake-model", "--provider", "fake",
                       "--tasks", "repair-python-calc", "--task-root", str(task_root),
                       "--output", str(output), "--run-id", "integration", "--trials", "2", "--workers", "2"]
            completed = subprocess.run(command, text=True, capture_output=True, timeout=30)
            self.assertEqual(completed.returncode, 0, completed.stderr + completed.stdout)
            report_path = output / "integration" / "results.json"
            report = json.loads(report_path.read_text())
            self.assertTrue(report["preflight"]["ok"])
            self.assertRegex(report["run"]["runner_sha256"], r"^[0-9a-f]{64}$")
            self.assertRegex(report["validation"][0]["package_sha256"], r"^[0-9a-f]{64}$")
            self.assertTrue((output / "integration" / "preflight" / "result.json").is_file())
            self.assertEqual(report["aggregate"]["overall"]["mean_score"], 1.0)
            self.assertEqual(report["aggregate"]["overall"]["median_task_score"], 1.0)
            self.assertEqual(report["aggregate"]["overall"]["input_tokens"], 10)
            self.assertEqual(report["aggregate"]["overall"]["median_task_input_tokens"], 5)
            self.assertEqual(report["aggregate"]["overall"]["median_task_cache_read_tokens"], 1)
            self.assertEqual(report["aggregate"]["overall"]["median_task_cache_write_tokens"], 2)
            self.assertEqual(report["aggregate"]["overall"]["tool_errors"], 0)
            self.assertEqual(len(report["results"]), 2)
            self.assertEqual({row["trial"] for row in report["results"]}, {1, 2})
            result = report["results"][0]
            self.assertEqual(result["terminal"], "completed")
            self.assertEqual(result["score"], 1.0)
            self.assertEqual(result["input_tokens"], 5)
            for trial_number in (1, 2):
                trial = output / "integration" / "trials" / "repair-python-calc" / f"trial-{trial_number}"
                self.assertTrue((trial / "events.jsonl").is_file())
                self.assertIn("return a + b", (trial / "final-workspace" / "calc.py").read_text())
            self.assertTrue((output / "integration" / "summary.md").is_file())
            summary = (output / "integration" / "summary.md").read_text()
            self.assertIn("Median task tokens", summary)
            self.assertIn("Median resources by task", summary)


class ContainerHarnessTests(unittest.TestCase):
    """Guard model billing and Devin telemetry without Docker or a provider."""

    def test_only_free_devin_models_are_accepted(self):
        """A billed lane or another vendor's model must never start a run."""
        self.assertEqual(harness_container.free_model("devin/swe-2-flash-max"), "swe-2-flash-max")
        self.assertEqual(harness_container.free_model("swe-2-1"), "swe-2-1")
        for model in ("devin/swe-2-flash-max-lightning", "swe-2-1-lightning", "swe-2-flash-fast",
                      "devin/claude-opus-5-5-medium", "devin/adaptive", "openai/swe-2-flash-max", "swe-2-flash"):
            with self.subTest(model=model), self.assertRaisesRegex(ValueError, "free"):
                harness_container.free_model(model)

    def test_session_database_yields_usage_and_tool_events(self):
        """Usage survives a killed run, copied rows count once and exec reads as bash."""
        assistant = {"message_id": "a", "role": "assistant", "content": "",
                     "tool_calls": [{"id": "c1", "name": "exec", "arguments": {"command": "false"}}],
                     "metadata": {"generation_model": "swe-2-flash-max", "finish_reason": "length",
                                  "metrics": {"input_tokens": 10, "output_tokens": 4, "cache_read_tokens": 6}}}
        tool = {"message_id": "t", "role": "tool", "content": "no", "tool_call_id": "c1",
                "metadata": {"extensions": {"chisel/tool_result_meta": {"success": True},
                                            "chisel/terminal_output": {"exit": {"exit_code": 1}}}}}
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory) / "sessions.db"
            database = sqlite3.connect(path)
            database.execute("create table message_nodes (row_id integer primary key, chat_message text)")
            database.executemany("insert into message_nodes (chat_message) values (?)",
                                 [(json.dumps(row),) for row in (assistant, assistant, tool)])
            database.commit()
            database.close()
            events, metrics = harness_container.session_report(path)
        self.assertEqual((metrics["input_tokens"], metrics["output_tokens"], metrics["cache_read_tokens"]), (10, 4, 6))
        self.assertEqual(metrics["total_tokens"], 20)
        self.assertEqual(metrics["models_used"], ["swe-2-flash-max"])
        self.assertEqual((metrics["length_stops"], metrics["final_stop_reason"], metrics["tool_errors"]), (1, "length", 1))
        self.assertEqual([(e["type"], e.get("toolName"), e.get("isError")) for e in events],
                         [("tool_execution_start", "bash", None), ("tool_execution_end", None, True)])
        self.assertTrue(metrics["telemetry"])

    def test_one_token_cache_probe_is_not_a_turn_or_a_truncation(self):
        """Devin CLI logs empty one-token replies that stop on "length"."""
        answer = {"message_id": "a", "role": "assistant", "content": "done",
                  "metadata": {"finish_reason": "stop", "metrics": {"input_tokens": 10, "output_tokens": 4}}}
        probe = {"message_id": "p", "role": "assistant", "content": "",
                 "metadata": {"finish_reason": "length", "metrics": {"input_tokens": 7, "output_tokens": 1}}}
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory) / "sessions.db"
            database = sqlite3.connect(path)
            database.execute("create table message_nodes (row_id integer primary key, chat_message text)")
            database.executemany("insert into message_nodes (chat_message) values (?)",
                                 [(json.dumps(row),) for row in (answer, probe)])
            database.commit()
            database.close()
            _, metrics = harness_container.session_report(path)
        self.assertEqual((metrics["turns"], metrics["length_stops"], metrics["final_stop_reason"], metrics["final_text"]),
                         (1, 0, "stop", "done"))
        # The probe was still a real request, so its tokens count.
        self.assertEqual((metrics["input_tokens"], metrics["output_tokens"]), (17, 5))

    def test_missing_session_database_is_missing_telemetry_not_zero_usage(self):
        events, metrics = harness_container.session_report(pathlib.Path("/nonexistent/sessions.db"))
        self.assertEqual((events, metrics["telemetry"]), ([], False))

    def test_devin_requires_a_container(self):
        """Devin runs with auto-approval, so it is never started on the host."""
        with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
            harness_bench.parse_args(["--harness", "devin", "--model", "devin/swe-2-flash-max"])

    def test_truncated_reply_is_not_a_completed_run(self):
        """An agent that stops on the output cap exits 0 but did not finish."""
        task = next(t for t in harness_bench.load_tasks(TASKS_ROOT) if t.id == "repair-python-calc")

        def truncated(config, instruction, root, workspace, artifact_dir, timeout):
            harness_bench.copy_contents(task.path / "solution", workspace)
            message = {"role": "assistant", "stopReason": "length", "content": [], "usage": {"output": 1}}
            (artifact_dir / "events.jsonl").write_text(json.dumps({"type": "message_end", "message": message}) + "\n")
            (artifact_dir / "stderr.log").write_text("")
            return 0.0, 0, "completed"

        with tempfile.TemporaryDirectory() as directory, mock.patch.object(harness_bench, "run_agent", truncated):
            config = harness_bench.RunConfig(binary=pathlib.Path("unused"), model="m", provider="", thinking="",
                                             user_profile=False, base_url="", output=pathlib.Path(directory),
                                             timeout_override=0)
            result = harness_bench.run_trial(task, 1, config)
        self.assertEqual((result["terminal"], result["passed"], result["length_stops"]), ("output_limit", False, 1))


if __name__ == "__main__":
    unittest.main()
