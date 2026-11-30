import json
import pathlib
import subprocess
import sys
import tempfile
import unittest


class ReconcilePublicTests(unittest.TestCase):
    def test_sample_command_writes_json(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        with tempfile.TemporaryDirectory() as directory:
            out = pathlib.Path(directory) / 'out.json'
            result = subprocess.run([
                sys.executable, 'reconcile.py', '--transactions', 'ledger/transactions.csv',
                '--settlements', 'ledger/settlements.csv', '--fx', 'ledger/fx_rates.csv', '--out', str(out)
            ], cwd=root, text=True, capture_output=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            value = json.loads(out.read_text())
            self.assertEqual(value['schema_version'], 1)
            self.assertIn('net_usd_cents', value)


if __name__ == '__main__':
    unittest.main()
