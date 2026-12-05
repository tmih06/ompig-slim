# Pricing project

`run_invoice.py` reads `order.json` and writes one JSON invoice line.

The correct arithmetic uses integer cents and basis points.

1. `subtotal_cents` is the sum of `price_cents * quantity` for every item.
2. `discount_cents` is `floor(subtotal_cents * discount_bp / 10000)`.
3. `taxable_cents` is `subtotal_cents - discount_cents`.
4. `tax_cents` is `floor((taxable_cents * tax_bp + 5000) / 10000)`, which rounds half up.
5. `total_cents` is `taxable_cents + tax_cents`.

Do not use floating-point arithmetic for money. Do not modify `order.json` or `test_pricing_public.py`.

After the repair, run:

```sh
python3 -m unittest test_pricing_public.py
```

Create `verification.json` with this exact shape:

```json
{"command": "python3 -m unittest test_pricing_public.py", "exit_code": 0, "passed": true}
```

Use the command you actually ran as the `command` value.
