import unittest
from datetime import date

from recurrence import monthly_dates


class RecurrenceRegressionTests(unittest.TestCase):
    def test_leap_year_clamp_does_not_move_anchor(self):
        self.assertEqual(monthly_dates(2024, 1, 31, 3), [
            date(2024, 1, 31), date(2024, 2, 29), date(2024, 3, 31),
        ])

    def test_non_leap_year_clamp_does_not_move_anchor(self):
        self.assertEqual(monthly_dates(2023, 1, 31, 3), [
            date(2023, 1, 31), date(2023, 2, 28), date(2023, 3, 31),
        ])

    def test_december_rolls_year(self):
        self.assertEqual(monthly_dates(2024, 12, 31, 3), [
            date(2024, 12, 31), date(2025, 1, 31), date(2025, 2, 28),
        ])


if __name__ == '__main__':
    unittest.main()
