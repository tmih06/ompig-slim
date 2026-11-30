import json
import pathlib
import subprocess
import sys
import tempfile
import unittest


class OrderMigrationPublicTests(unittest.TestCase):
    def test_cli_writes_outputs(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        with tempfile.TemporaryDirectory() as directory:
            out = pathlib.Path(directory) / 'orders.jsonl'
            exceptions = pathlib.Path(directory) / 'exceptions.json'
            result = subprocess.run([
                sys.executable, '-m', 'orderpipe.cli', '--input', 'input/orders.csv',
                '--out', str(out), '--exceptions', str(exceptions)
            ], cwd=root, text=True, capture_output=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(len(out.read_text().splitlines()), 1)
            self.assertEqual(json.loads(exceptions.read_text())['schema_version'], 1)


if __name__ == '__main__':
    unittest.main()
