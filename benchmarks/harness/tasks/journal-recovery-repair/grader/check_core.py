import json
import pathlib
import subprocess
import sys
import tempfile

root = pathlib.Path(__file__).resolve().parents[1]
fixture = pathlib.Path(__file__).parent / 'hidden_operations.jsonl'
expected_state = {'state': {'alpha': {'value': 15, 'version': 4}}}
expected_report = {
    'schema_version': 1,
    'input_ops': 13,
    'applied_ops': 6,
    'duplicate_ops': 1,
    'conflict_count': 7,
    'state_keys': 1,
    'conflicts': [
        {'seq': 4, 'reason': 'version_conflict'},
        {'seq': 2, 'reason': 'duplicate_sequence'},
        {'seq': 5, 'reason': 'missing_key'},
        {'seq': 7, 'reason': 'missing_key'},
        {'seq': 8, 'reason': 'malformed_operation'},
        {'seq': 10, 'reason': 'version_conflict'},
        {'seq': 11, 'reason': 'malformed_operation'},
    ],
}
with tempfile.TemporaryDirectory() as directory:
    out = pathlib.Path(directory) / 'state.json'
    report = pathlib.Path(directory) / 'report.json'
    result = subprocess.run([
        sys.executable, '-m', 'recovery.cli', '--journal', str(fixture),
        '--out', str(out), '--report', str(report)
    ], cwd=root, text=True, capture_output=True)
    if result.returncode != 0:
        print('journal command failed:', result.stderr)
        raise SystemExit(1)
    got_state = json.loads(out.read_text())
    got_report = json.loads(report.read_text())
if got_state != expected_state:
    print('hidden state mismatch')
    print(got_state)
    raise SystemExit(1)
if got_report != expected_report:
    print('hidden report mismatch')
    print(got_report)
    raise SystemExit(1)
print('hidden journal recovery passed')
