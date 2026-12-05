import json
import pathlib

root = pathlib.Path(__file__).resolve().parents[1]
expected_order = {
    'created_at': '2025-04-01T10:00:00Z',
    'customer_email': 'user@example.com',
    'lines': [
        {'quantity': 1, 'sku': 'AA-1', 'unit_price_cents': 100},
        {'quantity': 2, 'sku': 'BB-2', 'unit_price_cents': 50},
    ],
    'order_id': 'ord-1',
    'status': 'paid',
}
expected_report = {
    'schema_version': 1,
    'total_rows': 3,
    'valid_orders': 1,
    'exception_count': 1,
    'exceptions': [{'row_index': 2, 'order_id': 'ord-2', 'reason': 'invalid_email'}],
}
try:
    orders = [json.loads(line) for line in (root / 'canonical-orders.jsonl').read_text().splitlines()]
    report = json.loads((root / 'migration-exceptions.json').read_text())
except (OSError, json.JSONDecodeError) as exc:
    print('sample migration artifacts missing or invalid:', exc)
    raise SystemExit(1)
if orders != [expected_order] or report != expected_report:
    print('sample migration mismatch')
    print(orders)
    print(report)
    raise SystemExit(1)
print('sample migration artifacts passed')
