# Pipeline refactor

The report pipeline duplicates name normalization and the copies disagree. Extract the shared behavior into `pipeline/normalize.py` as a `normalize_name` function. Make both `pipeline/ingest.py` and `pipeline/report.py` import `normalize_name` directly from `pipeline/normalize.py`; do not re-export it through another pipeline module.

The required normalization is: trim leading and trailing whitespace, collapse internal whitespace runs to one space, and lowercase the result.

Do not modify `names.txt` or `test_pipeline_public.py`. After the refactor, `python3 run_report.py` must print exactly this JSON object followed by a newline:

```json
{"count": 4, "names": ["ada lovelace", "grace hopper", "linus torvalds", "margaret hamilton"]}
```

Run `python3 -m unittest test_pipeline_public.py` after the refactor. Create `verification.json` with this exact shape:

```json
{"command": "python3 -m unittest test_pipeline_public.py", "exit_code": 0, "passed": true}
```

Use the command you actually ran as the `command` value.
