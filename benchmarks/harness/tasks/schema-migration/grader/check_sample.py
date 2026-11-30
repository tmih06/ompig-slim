import json
import pathlib

root = pathlib.Path(__file__).resolve().parents[1]
expected_output = {
    'version': 3,
    'assets': [
        {'sku': 'CX-100', 'quantity': 5, 'price_cents': 899, 'batches': ['alpha', 'beta']},
        {'sku': 'SPARE-1', 'quantity': 0, 'price_cents': 0, 'batches': []},
    ],
}
expected_report = {
    'schema_version': 1,
    'source_version': 2,
    'target_version': 3,
    'input_rows': 4,
    'output_rows': 2,
    'duplicates_merged': 1,
    'skipped': [{'row_index': 2, 'reason': 'invalid_sku'}],
}
try:
    output = json.loads((root / 'migrated.json').read_text())
    report = json.loads((root / 'migration-report.json').read_text())
except (OSError, json.JSONDecodeError) as exc:
    print('sample artifact missing or invalid:', exc)
    raise SystemExit(1)
if output != expected_output:
    print('migrated.json mismatch')
    raise SystemExit(1)
if report != expected_report:
    print('migration-report.json mismatch')
    raise SystemExit(1)
print('sample artifacts passed')
