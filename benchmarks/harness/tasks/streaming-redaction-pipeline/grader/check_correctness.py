import json
import pathlib
import subprocess
import sys
import tempfile

root = pathlib.Path(__file__).resolve().parents[1]
fixture = pathlib.Path(__file__).parent / 'hidden.jsonl'
expected_lines = [
    {'id': 'r1', 'password': '[redacted]', 'nested': {'token': '[redacted]', 'keep': 1}},
    {'id': 'r2', 'items': [{'api_key': '[redacted]', 'value': 2}], 'secret_note': '[redacted]'},
    {'_redaction_error': 'invalid_json', 'line': 3},
    ['array', {'secret_inner': '[redacted]', 'safe': 'no'}],
    {'SECRET_UPPER': '[redacted]', 'secret_lower': '[redacted]'},
    {'token': '[redacted]', 'nested': [{'password': '[redacted]'}, 'plain'], 'count': 2},
    {'_redaction_error': 'invalid_json', 'line': 7},
]
expected_summary = {
    'schema_version': 1,
    'input_lines': 7,
    'output_lines': 7,
    'invalid_json_lines': 2,
    'redacted_values': 9,
}
with tempfile.TemporaryDirectory() as directory:
    out = pathlib.Path(directory) / 'out.jsonl'
    summary = pathlib.Path(directory) / 'summary.json'
    result = subprocess.run([
        sys.executable, 'redact_stream.py', '--input', str(fixture),
        '--output', str(out), '--summary', str(summary)
    ], cwd=root, text=True, capture_output=True)
    if result.returncode != 0:
        print('redaction command failed:', result.stderr)
        raise SystemExit(1)
    got_lines = [json.loads(line) for line in out.read_text().splitlines()]
    got_summary = json.loads(summary.read_text())
if got_lines != expected_lines:
    print('hidden redaction output mismatch')
    print(got_lines)
    raise SystemExit(1)
if got_summary != expected_summary:
    print('hidden summary mismatch')
    print(got_summary)
    raise SystemExit(1)
print('hidden redaction correctness passed')
