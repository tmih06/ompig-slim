import json
import pathlib
import subprocess
import sys
import tempfile
import unittest


class MigrationPublicTests(unittest.TestCase):
    def test_cli_writes_outputs(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        with tempfile.TemporaryDirectory() as directory:
            out = pathlib.Path(directory) / 'out.json'
            report = pathlib.Path(directory) / 'report.json'
            result = subprocess.run(
                [sys.executable, '-m', 'migration_tool.cli', 'migrate', str(root / 'data' / 'db.json'),
                 '--out', str(out), '--report', str(report)],
                cwd=root, text=True, capture_output=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(json.loads(out.read_text())['version'], 3)
            self.assertEqual(json.loads(report.read_text())['target_version'], 3)


if __name__ == '__main__':
    unittest.main()
