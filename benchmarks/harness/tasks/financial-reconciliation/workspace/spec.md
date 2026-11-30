# Reconciliation specification

Implement:

```sh
python3 reconcile.py --transactions CSV --settlements CSV --fx CSV --out JSON
```

Transactions columns: `id,merchant,type,gross_cents,currency,fee_bps,settled_at,original_id`.
Settlements columns: `transaction_id,settled_cents,currency`.
FX columns: `currency,usd_numerator,usd_denominator`; the rate is
numerator/denominator USD per currency unit.

Apply the first matching rejection rule per row:

1. `duplicate_id`: a transaction id repeats. The first row claims the id.
2. `invalid_amount`: `gross_cents` or `fee_bps` is not an integer, a sale
   has a negative gross amount, a refund has a non-negative gross amount,
   or `fee_bps` is negative.
3. `unmatched_refund`: a refund's `original_id` does not name a prior
   non-duplicate sale.
4. `missing_settlement`: no settlement row has the transaction id.
5. `settlement_mismatch`: the first settlement row for the id does not
   match the absolute gross amount and currency.
6. `unsettled`: `settled_at` is empty.

Valid rows contribute to `net_usd_cents`:

- Calculate the fee as `abs(gross_cents) * fee_bps / 10000`, rounded half
  up to an integer.
- Signed net is gross minus fee for sales and gross plus fee for refunds
  (refund gross values are negative).
- Convert the absolute signed net with the row's FX rate, round half up,
  then reapply the sign.
- Sum the signed USD values exactly as integers.

Write JSON with exactly these keys:

```json
{
  "schema_version": 1,
  "total_transactions": 0,
  "settled_count": 0,
  "exception_count": 0,
  "net_usd_cents": 0,
  "exceptions": []
}
```

`exceptions` entries are exactly `{"id": "...", "reason": "..."}` sorted by
id and then reason. `settled_count` counts valid rows only. `total_transactions`
counts all transaction rows including exceptions.
