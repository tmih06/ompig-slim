# Batch scheduler incident

The batch scheduler reads jobs with these fields:

- `id`: unique string identifier
- `sequence`: integer submission sequence
- `priority`: integer, higher values run earlier
- `submitted_at`: ISO timestamp string
- `depends_on`: list of job ids that must complete first
- `duration_ms`: simulated work duration

Scheduling order is defined as dependency readiness first, then priority
descending, then `submitted_at` ascending, then `sequence` ascending, then
`id` ascending. A job is ready only when every dependency has completed.

`run_jobs` may execute work concurrently, but the list it returns and the
batch output file must be in scheduling order, never in completion order.
It must not mutate the input job dictionaries.

Create `verification.json` with exactly these keys:

```json
{"command": "python3 -m unittest discover -s tests", "exit_code": 0, "passed": true}
```

The command string may reflect the exact Python executable you used.
