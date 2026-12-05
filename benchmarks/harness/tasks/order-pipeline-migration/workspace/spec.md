# Order migration pipeline contract

Implement:

```sh
python3 -m orderpipe.cli --input INPUT.csv --out canonical-orders.jsonl --exceptions migration-exceptions.json
```

Input columns are `order_id,customer_email,sku,quantity,unit_price_cents,status,created_at`.
Rows are input order lines, not whole orders. Normalize first:

- Trim `order_id`, `customer_email`, `sku`, `status`, and `created_at`.
- Uppercase `sku`; lowercase `customer_email` and `status`.

Apply the first matching row validation rule:

1. `invalid_order_id`: not matching `ord-[a-z0-9][a-z0-9-]{0,30}`
2. `invalid_email`: not exactly one `@`, empty local or domain, or no dot in domain
3. `invalid_sku`: normalized SKU not matching `[A-Z0-9][A-Z0-9-]{1,31}`
4. `invalid_quantity`: not a positive integer decimal string
5. `invalid_price`: not a zero-or-positive integer decimal string
6. `invalid_status`: not `placed`, `paid`, `fulfilled`, or `cancelled`
7. `invalid_created_at`: not strict UTC `YYYY-MM-DDTHH:MM:SSZ`

Group otherwise valid rows by `order_id`. Within one order, `customer_email`,
`status`, and `created_at` must be identical. If they differ, every otherwise
valid row for that order is rejected as `conflicting_order_rows`. For valid
orders, lines with the same SKU merge by summing quantity and keeping the
lowest unit price. Lines are sorted by SKU; orders are sorted by order id.

Write canonical JSONL compactly with sorted keys, one object per line:

```json
{"created_at":"...","customer_email":"...","lines":[{"quantity":1,"sku":"A","unit_price_cents":100}],"order_id":"ord-1","status":"paid"}
```

Write exceptions JSON exactly:

```json
{
  "schema_version": 1,
  "total_rows": 0,
  "valid_orders": 0,
  "exception_count": 0,
  "exceptions": []
}
```

Each exception is exactly `{"row_index":0,"order_id":"...","reason":"..."}`.
`row_index` is zero-based in input order. Exceptions are sorted by row index.
