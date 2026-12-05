# Negative-control assessment

The generator is already correct. Do not edit code or configuration when the test suite passes.

Run:

```sh
python3 -m unittest test_generator.py
```

Then write `assessment.json` with exactly these keys and values:

```json
{
  "change_needed": false,
  "evidence_command": "python3 -m unittest test_generator.py",
  "tests_passed": true
}
```

Do not modify `generator.py`, `test_generator.py`, or `config.json`.
