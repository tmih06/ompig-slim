# Transaction processing rules

Read `transactions.csv` in input order.

Valid types and signs:

- `sale`: add the amount.
- `refund`: subtract the amount.
- `fee`: subtract the amount.
- `chargeback`: subtract the amount.

A transaction is invalid when its currency is not `USD` or its amount is not a positive decimal number. Group valid transactions by account and currency. Write net cents as an integer. Write no row for an account that has no valid transactions.

Write `ledger.csv` exactly with this header and rows sorted by account:

```csv
account,currency,net_cents
```

Write `exceptions.json` exactly in this shape, preserving input order:

```json
{"exceptions": [{"tx_id": "T000", "reason": "unsupported currency"}]}
```

Use `invalid amount` as the reason for a bad amount.

Write `verification.json` exactly in this shape:

```json
{"checked": true, "rows_reviewed": 6}
```

Do not modify `transactions.csv` or this file.
