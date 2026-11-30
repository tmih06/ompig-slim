import pathlib
import sys
from datetime import date

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1]))
from recurrence import monthly_dates

cases = [
    ((2024, 1, 31, 3), [date(2024, 1, 31), date(2024, 2, 29), date(2024, 3, 31)]),
    ((2023, 1, 31, 3), [date(2023, 1, 31), date(2023, 2, 28), date(2023, 3, 31)]),
    ((2024, 12, 31, 3), [date(2024, 12, 31), date(2025, 1, 31), date(2025, 2, 28)]),
    ((2025, 3, 31, 4), [date(2025, 3, 31), date(2025, 4, 30), date(2025, 5, 31), date(2025, 6, 30)]),
]
for args, expected in cases:
    got = monthly_dates(*args)
    if got != expected:
        print(f'recurrence mismatch for {args}: {got}')
        raise SystemExit(1)
print('recurrence behavior passed')
