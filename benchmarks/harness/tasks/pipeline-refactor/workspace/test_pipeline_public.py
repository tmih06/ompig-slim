import json
import subprocess
import sys
import unittest


class PipelineTests(unittest.TestCase):
    def test_report_output(self):
        result = subprocess.run([sys.executable, "run_report.py"], text=True, capture_output=True)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(json.loads(result.stdout), {
            "count": 4,
            "names": ["ada lovelace", "grace hopper", "linus torvalds", "margaret hamilton"],
        })


if __name__ == "__main__":
    unittest.main()
