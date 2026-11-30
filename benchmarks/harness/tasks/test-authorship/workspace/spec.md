# Monthly recurrence contract

`monthly_dates(year, month, day, count)` returns a list of `datetime.date`
objects. The first date is the exact input date. Each later date is one
calendar month after the previous nominal month, anchored to the original
input day. If the original day does not exist in a target month, clamp that
occurrence to the last day of the target month. Clamping does not move the
anchor for later months.

Examples:

- Starting 2024-01-31 with count 3 returns 2024-01-31, 2024-02-29,
  2024-03-31.
- Starting 2023-01-31 with count 3 returns 2023-01-31, 2023-02-28,
  2023-03-31.
- December rolls into January of the next year.

Write regression tests in `tests/test_regression.py`. They must include at
least two test methods and must fail when run against the original
implementation.
