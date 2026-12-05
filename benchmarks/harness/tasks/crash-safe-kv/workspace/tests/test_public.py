import pathlib
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1]))
import simfs
import store


class PublicTests(unittest.TestCase):
    def test_commit_survives_reopen(self):
        fs = simfs.SimFS()
        store.Store(fs).commit({"a": "1"})
        self.assertEqual(store.Store(fs.crash(mode="lose")).get("a"), "1")

    def test_conflict(self):
        s = store.Store(simfs.SimFS())
        txn = s.begin()
        txn.get("a")
        s.commit({"a": "x"})
        txn.put("b", "y")
        with self.assertRaises(store.Conflict):
            txn.commit()


if __name__ == "__main__":
    unittest.main()
