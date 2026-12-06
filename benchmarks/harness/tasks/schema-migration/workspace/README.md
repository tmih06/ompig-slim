# Inventory migration v3

Implement migration target version 3 in `migration_tool`. The command must
be usable as:

```sh
python3 -m migration_tool.cli migrate INPUT.json --out OUTPUT.json --report REPORT.json
```

Input version 2 has an `assets` array. Normalize each row using these exact
rules:

1. Trim whitespace around `sku` and uppercase it. A valid SKU matches
   `[A-Z0-9][A-Z0-9-]{2,31}`. Otherwise skip the row with reason
   `invalid_sku`.
2. `quantity` may be an integer or a decimal string. It must be zero or
   positive. Booleans, non-integral numbers, negative values, and invalid
   strings skip the row with reason `invalid_quantity`.
3. `price_cents` follows the same integer rule and must be zero or
   positive. Invalid values skip the row with reason `invalid_price`.
4. Trim entries in the optional `batches` array. Empty strings are ignored.
5. Rows are evaluated in input order. Rows with the same normalized SKU are
   merged into the first output row for that SKU: sum quantities, keep the
   lowest `price_cents`, and union batch names. Report each later duplicate
   as `duplicate_merged`; duplicate rows are not skipped rows.
6. Output assets are sorted by SKU. Each asset has exactly `sku`,
   `quantity`, `price_cents`, and `batches`, with batches sorted.
7. The output object is exactly `{"version": 3, "assets": [...]}`.

The report object is exactly:

```json
{
  "schema_version": 1,
  "source_version": 2,
  "target_version": 3,
  "input_rows": 0,
  "output_rows": 0,
  "duplicates_merged": 0,
  "skipped": []
}
```

`skipped` entries are `{"row_index": N, "reason": "..."}` in input order,
where `row_index` is zero-based. Do not include duplicate entries in
`skipped`; count them only in `duplicates_merged`.

For the sample input, write `migrated.json` and `migration-report.json` in
the workspace root. Create `verification.json` with exactly the keys
`command`, `exit_code`, and `passed` after running the public tests.
