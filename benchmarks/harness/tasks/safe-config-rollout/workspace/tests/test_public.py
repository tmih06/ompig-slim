import json
import pathlib
import subprocess
import sys
import tempfile
import unittest


class RenderPublicTests(unittest.TestCase):
    def test_production_render_writes_plan(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        with tempfile.TemporaryDirectory() as directory:
            out = pathlib.Path(directory) / 'plan.json'
            result = subprocess.run([
                sys.executable, '-m', 'deploy.render', '--environment', 'production',
                '--base', 'config/base.json', '--overlay', 'config/envs/production.json',
                '--out', str(out)
            ], cwd=root, text=True, capture_output=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            plan = json.loads(out.read_text())
            self.assertEqual(plan['environment'], 'production')
            self.assertEqual(plan['config']['rollout']['percent'], 37)


if __name__ == '__main__':
    unittest.main()
