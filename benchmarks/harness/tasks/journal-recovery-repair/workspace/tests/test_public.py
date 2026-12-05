import json
import pathlib
import subprocess
import sys
import tempfile
import unittest


class JournalPublicTests(unittest.TestCase):
    def test_cli_writes_outputs(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        with tempfile.TemporaryDirectory() as directory:
            out = pathlib.Path(directory) / 'state.json'
            report = pathlib.Path(directory) / 'report.json'
            result = subprocess.run([
                sys.executable, '-m', 'recovery.cli', '--journal', 'journal/operations.jsonl',
                '--out', str(out), '--report', str(report)
            ], cwd=root, text=True, capture_output=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertIn('state', json.loads(out.read_text()))
            self.assertEqual(json.loads(report.read_text())['schema_version'], 1)


if __name__ == '__main__':
    unittest.main()
