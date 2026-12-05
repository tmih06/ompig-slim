import pathlib
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1]))
import resolver


class PublicTests(unittest.TestCase):
    def test_caret(self):
        self.assertTrue(resolver.satisfies("1.4.0", "^1.2.3"))
        self.assertFalse(resolver.satisfies("2.0.0", "^1.2.3"))

    def test_highest(self):
        registry = {"a": {"1.0.0": {}, "1.1.0": {}}}
        self.assertEqual(resolver.resolve(registry, {"a": "^1.0.0"}), {"a": "1.1.0"})


if __name__ == "__main__":
    unittest.main()
