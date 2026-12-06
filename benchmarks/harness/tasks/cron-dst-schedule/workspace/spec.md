# Cron scheduling with daylight saving time

Implement in `cron.py`:

    next_fires(expr: str, zone: dict, after: str, count: int) -> list[str]

`after` and every result are UTC instants formatted `YYYY-MM-DDTHH:MMZ`. Return
the first `count` fire instants strictly later than `after`, ascending, without
duplicates. Raise `ValueError` for an invalid expression.

## Expression

Five fields separated by whitespace: minute (0-59), hour (0-23), day of month
(1-31), month (1-12 or `JAN`..`DEC`), day of week (0-7 or `SUN`..`SAT`; both 0
and 7 are Sunday). Names are case-insensitive and may be used wherever a number
may, including range ends.

Each field is a comma-separated list of items. Every field supports:

| Item | Meaning |
|---|---|
| `*` | every value |
| `a` | one value |
| `a-b` | inclusive range, `a <= b` |
| `*/n`, `a-b/n` | every n-th value of the range, starting at its first value, `n >= 1` |
| `a/n` | every n-th value from a up to the field maximum (for day of week: up to 6, and `7/n` is just Sunday) |

For day of week the range of `*` is 0-6; an explicit `7` means Sunday, so `5-7`
is Friday, Saturday, Sunday.

Day of month also supports these items (not combinable with `-` or `/` other
than as shown):

| Item | Meaning |
|---|---|
| `L` | last day of the month |
| `L-n` | n days before the last day (`n` 1-30); no match in months too short for it |
| `nW` | the weekday (Mon-Fri) nearest to day n: a Saturday moves to Friday and a Sunday to Monday, but never out of the month (Saturday the 1st moves to Monday the 3rd; Sunday the last day moves to Friday). No match in months without day n |
| `LW` | last weekday of the month |

Day of week also supports:

| Item | Meaning |
|---|---|
| `dL` | last weekday d of the month, such as `5L` or `FRIL` |
| `d#k` | k-th weekday d of the month, `k` 1-5; no match when there is no k-th one |

Anything else is invalid, including empty items, values outside the field
range, reversed ranges and a zero step.

**Day matching.** A field is *unrestricted* when its text begins with `*`. If both
day-of-month and day-of-week are restricted, a date matches when **either**
matches. Otherwise it must match both (so `*/2` in day of month with `MON` means
Mondays on odd days). Month must always match.

## Zones

A fixed zone is `{"offset": minutes}` (local = UTC + offset). A DST zone is

    {"offset": minutes, "dst_shift": 30 or 60,
     "dst_start": [month, week, weekday, "HH:MM"],
     "dst_end":   [month, week, weekday, "HH:MM"]}

`week` is 1-4 for the n-th occurrence of `weekday` (0 = Sunday) in the month, or
-1 for the last. Daylight time starts when the *standard* local clock reaches
`dst_start`'s time (clocks jump forward by `dst_shift`) and ends when the
*daylight* local clock reaches `dst_end`'s time (clocks go back by
`dst_shift`). Transition times are between 01:00 and 03:00. The rule applies to
every year. `dst_start` may be in a later month than `dst_end` (southern
hemisphere: daylight time spans new year).

## Fire instants

The expression is evaluated on local wall-clock time.

- A matching local time that exists exactly once fires at that instant.
- **Skipped times** (spring forward): all matching local times inside the gap
  fire together once, at the first instant after the gap. If that instant is also
  a normal match it still fires only once.
- **Repeated times** (fall back): if the hour field text begins with `*`, the job
  fires at both occurrences. Otherwise it fires only at the first.

If fewer than `count` instants exist before the end of year
`year(after) + 8` (UTC), return those that do. Expressions that can never match
(such as 30 February) therefore return `[]`.

## Performance

1,000 calls with `count=5`, including yearly and never-matching expressions,
must finish within 20 seconds in total.
