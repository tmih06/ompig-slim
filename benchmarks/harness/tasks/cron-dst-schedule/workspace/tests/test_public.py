import pathlib
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1]))
import cron


class PublicTests(unittest.TestCase):
    def test_daily_utc(self):
        self.assertEqual(cron.next_fires("30 9 * * *", {"offset": 0}, "2025-03-01T09:30Z", 2),
                         ["2025-03-02T09:30Z", "2025-03-03T09:30Z"])

    def test_fixed_offset(self):
        self.assertEqual(cron.next_fires("0 0 1 JAN *", {"offset": 60}, "2025-06-01T00:00Z", 1),
                         ["2025-12-31T23:00Z"])


if __name__ == "__main__":
    unittest.main()
