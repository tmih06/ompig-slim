import unittest

from streamclean.dedupe import dedupe_records


class DedupePublicTests(unittest.TestCase):
    def test_highest_version_wins(self):
        rows = [
            {'tenant': 'a', 'external_id': '1', 'version': 1, 'payload': 'old'},
            {'tenant': 'a', 'external_id': '1', 'version': 2, 'payload': 'new'},
        ]
        self.assertEqual(dedupe_records(rows)[0]['payload'], 'new')

    def test_different_keys_remain(self):
        rows = [
            {'tenant': 'a', 'external_id': '1', 'version': 1, 'payload': 'one'},
            {'tenant': 'a', 'external_id': '2', 'version': 1, 'payload': 'two'},
        ]
        self.assertEqual(len(dedupe_records(rows)), 2)


if __name__ == '__main__':
    unittest.main()
