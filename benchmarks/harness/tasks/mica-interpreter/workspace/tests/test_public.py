import pathlib
import subprocess
import sys
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[1]


def run(source):
    with tempfile.TemporaryDirectory() as directory:
        path = pathlib.Path(directory) / "p.mica"
        path.write_text(source)
        done = subprocess.run([sys.executable, str(ROOT / "mica.py"), str(path)], capture_output=True, text=True)
        return done.returncode, done.stdout


class PublicTests(unittest.TestCase):
    def test_hello(self):
        self.assertEqual(run('print("hi", [1, "a"]);'), (0, 'hi [1, "a"]\n'))

    def test_uncaught(self):
        self.assertEqual(run("let a = 1;\nprint(a / 0);"), (1, "uncaught error at line 2: division by zero\n"))


if __name__ == "__main__":
    unittest.main()
