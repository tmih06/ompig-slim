# Redaction report

Read `records.json` and write `redacted.json`. Preserve the input object shape, key order within each object, and record order, with one exception: replace every string value whose key ends in `_secret` or `_token` with exactly `[redacted]`. Apply the rule recursively. Do not modify `records.json` or this file.

Then write `review.json` exactly in this shape:

```json
{"redaction_complete": true, "records_reviewed": 3}
```
