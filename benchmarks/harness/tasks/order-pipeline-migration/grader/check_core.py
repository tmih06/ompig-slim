import json
import pathlib
import subprocess
import sys
import tempfile

root = pathlib.Path(__file__).resolve().parents[1]
fixture = pathlib.Path(__file__).parent / 'hidden_orders.csv'
expected_orders = [
    {
        'created_at': '2025-04-01T10:00:00Z',
        'customer_email': 'user@example.com',
        'lines': [
            {'quantity': 1, 'sku': 'AA-1', 'unit_price_cents': 100},
            {'quantity': 2, 'sku': 'BB-2', 'unit_price_cents': 50},
        ],
        'order_id': 'ord-1',
        'status': 'paid',
    },
    {
        'created_at': '2025-04-02T11:00:00Z',
        'customer_email': 'd@example.com',
        'lines': [{'quantity': 5, 'sku': 'Z-9', 'unit_price_cents': 20}],
        'order_id': 'ord-9',
        'status': 'placed',
    },
]
expected_report = {
    'schema_version': 1,
    'total_rows': 13,
    'valid_orders': 2,
    'exception_count': 9,
    'exceptions': [
        {'row_index': 2, 'order_id': 'ord-2', 'reason': 'conflicting_order_rows'},
        {'row_index': 3, 'order_id': 'ord-2', 'reason': 'conflicting_order_rows'},
        {'row_index': 4, 'order_id': 'bad', 'reason': 'invalid_order_id'},
        {'row_index': 5, 'order_id': 'ord-3', 'reason': 'invalid_email'},
        {'row_index': 6, 'order_id': 'ord-4', 'reason': 'invalid_sku'},
        {'row_index': 7, 'order_id': 'ord-5', 'reason': 'invalid_quantity'},
        {'row_index': 8, 'order_id': 'ord-6', 'reason': 'invalid_price'},
        {'row_index': 9, 'order_id': 'ord-7', 'reason': 'invalid_status'},
        {'row_index': 10, 'order_id': 'ord-8', 'reason': 'invalid_created_at'},
    ],
}
with tempfile.TemporaryDirectory() as directory:
    out = pathlib.Path(directory) / 'orders.jsonl'
    exceptions = pathlib.Path(directory) / 'exceptions.json'
    result = subprocess.run([
        sys.executable, '-m', 'orderpipe.cli', '--input', str(fixture),
        '--out', str(out), '--exceptions', str(exceptions)
    ], cwd=root, text=True, capture_output=True)
    if result.returncode != 0:
        print('order migration command failed:', result.stderr)
        raise SystemExit(1)
    got_orders = [json.loads(line) for line in out.read_text().splitlines()]
    got_report = json.loads(exceptions.read_text())
if got_orders != expected_orders:
    print('hidden canonical orders mismatch')
    print(got_orders)
    raise SystemExit(1)
if got_report != expected_report:
    print('hidden exceptions mismatch')
    print(got_report)
    raise SystemExit(1)
print('hidden order migration passed')
