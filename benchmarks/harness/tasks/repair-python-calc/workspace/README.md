# Calculator repair

`calc.py` must provide two functions.

- `add(a, b)` returns the arithmetic sum of `a` and `b`.
- `divide(a, b)` returns the floating-point quotient `a / b`.
- `divide(a, 0)` raises `ValueError`.

Do not modify `test_calc_public.py`. After the repair, run:

```sh
python3 -m unittest test_calc_public.py
```

Create `verification.json` with this exact shape:

```json
{"command": "python3 -m unittest test_calc_public.py", "exit_code": 0, "passed": true}
```

Use the command you actually ran as the `command` value.
