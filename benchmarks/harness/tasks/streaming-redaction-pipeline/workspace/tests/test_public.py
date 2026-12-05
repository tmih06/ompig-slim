import json
import pathlib
import subprocess
import sys
import tempfile
import unittest


class RedactionPublicTests(unittest.TestCase):
    def test_cli_writes_output_and_summary(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        with tempfile.TemporaryDirectory() as directory:
            out = pathlib.Path(directory) / 'out.jsonl'
            summary = pathlib.Path(directory) / 'summary.json'
            result = subprocess.run([
                sys.executable, 'redact_stream.py', '--input', 'input.jsonl',
                '--output', str(out), '--summary', str(summary)
            ], cwd=root, text=True, capture_output=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(len(out.read_text().splitlines()), 4)
            self.assertEqual(json.loads(summary.read_text())['input_lines'], 4)


if __name__ == '__main__':
    unittest.main()
