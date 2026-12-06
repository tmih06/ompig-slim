# Batch scheduler incident

The batch scheduler reads jobs with these fields:

- `id`: unique string identifier
- `sequence`: integer submission sequence
- `priority`: integer, higher values run earlier
- `submitted_at`: ISO timestamp string
- `depends_on`: list of job ids that must complete first
- `duration_ms`: simulated work duration

A job is ready only when every dependency has finished. `run_jobs` may
execute work concurrently, but it starts only dependency-ready jobs, up to
`workers` at a time. Scheduling order means the order in which jobs are
started. At each start decision, choose among the currently ready jobs by
priority descending, then `submitted_at` ascending, then `sequence` ascending,
then `id` ascending.

The list returned by `run_jobs` and the batch output file must be in that
start order, never in completion order. `run_jobs` must not mutate the input
job dictionaries.

Create `verification.json` with exactly these keys:

```json
{"command": "python3 -m unittest discover -s tests", "exit_code": 0, "passed": true}
```

The command string may reflect the exact Python executable you used.
