import unittest

import calc


class PublicCalcTests(unittest.TestCase):
    def test_add_positive_numbers(self):
        self.assertEqual(calc.add(2, 3), 5)

    def test_divide_positive_numbers(self):
        self.assertEqual(calc.divide(7, 2), 3.5)


if __name__ == "__main__":
    unittest.main()
