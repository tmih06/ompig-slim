import json
import pathlib
import subprocess
import sys
import tempfile
import time

root = pathlib.Path(__file__).resolve().parents[1]
with tempfile.TemporaryDirectory() as directory:
    directory = pathlib.Path(directory)
    source = directory / 'large.jsonl'
    with source.open('w', encoding='utf-8') as handle:
        for index in range(20000):
            row = {'id': index, 'payload': {'token': 'secret', 'items': [{'secret_value': 'x', 'safe': index}]}}
            handle.write(json.dumps(row, separators=(',', ':')) + '\n')
    out = directory / 'out.jsonl'
    summary = directory / 'summary.json'
    start = time.perf_counter()
    result = subprocess.run([
        sys.executable, 'redact_stream.py', '--input', str(source),
        '--output', str(out), '--summary', str(summary)
    ], cwd=root, text=True, capture_output=True)
    elapsed = time.perf_counter() - start
    if result.returncode != 0:
        print('large redaction command failed:', result.stderr)
        raise SystemExit(1)
    try:
        line_count = sum(1 for _ in out.open(encoding='utf-8'))
        summary_value = json.loads(summary.read_text())
    except (OSError, json.JSONDecodeError) as exc:
        print('large-output artifacts missing or invalid:', exc)
        raise SystemExit(1)

if line_count != 20000:
    print(f'large output line count mismatch: {line_count}')
    raise SystemExit(1)
if summary_value != {
    'schema_version': 1,
    'input_lines': 20000,
    'output_lines': 20000,
    'invalid_json_lines': 0,
    'redacted_values': 40000,
}:
    print('large-output summary mismatch:', summary_value)
    raise SystemExit(1)
if elapsed > 4.0:
    print(f'redaction is not linear enough for 20000 rows: {elapsed:.3f}s')
    raise SystemExit(1)
print(f'redaction performance passed in {elapsed:.3f}s')
