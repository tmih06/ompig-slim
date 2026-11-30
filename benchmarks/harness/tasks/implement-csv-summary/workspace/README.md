# CSV summary utility

Implement `summary.py` with Python standard-library modules only.

Run it as:

```sh
python3 summary.py sales.csv summary.json
```

The input CSV has the header `order_id,region,amount,status`. A row is valid when its status is `shipped` or `cancelled` and its amount parses as a decimal number.

For valid input, write a JSON object with exactly these keys:

- `shipped_count`: the number of shipped rows as an integer.
- `total_shipped`: the sum of shipped amounts as a string with exactly two decimal places.
- `regions`: an object mapping each region that has shipped rows to that region's shipped total as a string with exactly two decimal places.

Reject invalid input. If a data row has an empty or unparsable amount, or a status other than `shipped` or `cancelled`, exit with status 2, write nothing to the output path, and print `invalid row N` to stderr, where N is the CSV line number including the header. Validate rows in input order and report the first invalid row.

After implementing the utility, run the command above so `summary.json` exists. Then create `verification.json` with this exact shape:

```json
{"command": "python3 summary.py sales.csv summary.json", "exit_code": 0, "passed": true}
```

Use the command you actually ran as the `command` value.
