import unittest
from datetime import date

from recurrence import monthly_dates


class RecurrencePublicTests(unittest.TestCase):
    def test_midmonth_dates(self):
        self.assertEqual(monthly_dates(2025, 1, 15, 3), [
            date(2025, 1, 15), date(2025, 2, 15), date(2025, 3, 15),
        ])


if __name__ == '__main__':
    unittest.main()
