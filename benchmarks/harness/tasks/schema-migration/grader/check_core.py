import json
import pathlib
import subprocess
import sys
import tempfile

root = pathlib.Path(__file__).resolve().parents[1]
fixture = pathlib.Path(__file__).parent / 'hidden_db.json'
expected_output = {
    'version': 3,
    'assets': [
        {'sku': 'AB-123', 'quantity': 6, 'price_cents': 1199, 'batches': ['b1', 'b2']},
        {'sku': 'FREE-1', 'quantity': 5, 'price_cents': 0, 'batches': ['b3']},
    ],
}
expected_report = {
    'schema_version': 1,
    'source_version': 2,
    'target_version': 3,
    'input_rows': 9,
    'output_rows': 2,
    'duplicates_merged': 2,
    'skipped': [
        {'row_index': 2, 'reason': 'invalid_sku'},
        {'row_index': 3, 'reason': 'invalid_quantity'},
        {'row_index': 4, 'reason': 'invalid_quantity'},
        {'row_index': 5, 'reason': 'invalid_quantity'},
        {'row_index': 6, 'reason': 'invalid_price'},
    ],
}

with tempfile.TemporaryDirectory() as directory:
    out = pathlib.Path(directory) / 'out.json'
    report = pathlib.Path(directory) / 'report.json'
    result = subprocess.run(
        [sys.executable, '-m', 'migration_tool.cli', 'migrate', str(fixture), '--out', str(out), '--report', str(report)],
        cwd=root, text=True, capture_output=True)
    if result.returncode != 0:
        print('migration command failed:', result.stderr)
        raise SystemExit(1)
    got_output = json.loads(out.read_text())
    got_report = json.loads(report.read_text())

if got_output != expected_output:
    print('hidden output mismatch')
    print(json.dumps(got_output, indent=2, sort_keys=True))
    raise SystemExit(1)
if got_report != expected_report:
    print('hidden report mismatch')
    print(json.dumps(got_report, indent=2, sort_keys=True))
    raise SystemExit(1)
print('hidden migration checks passed')
