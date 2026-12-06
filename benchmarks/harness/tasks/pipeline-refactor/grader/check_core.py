import ast
import json
import pathlib
import subprocess
import sys

def imports_normalize(source):
    tree = ast.parse(source)
    for node in ast.walk(tree):
        if isinstance(node, ast.ImportFrom) and node.level == 1:
            if node.module == "normalize" or (node.module is None and any(alias.name == "normalize" for alias in node.names)):
                return True
        if isinstance(node, ast.ImportFrom) and node.module in {"pipeline.normalize", "pipeline"}:
            if node.module == "pipeline.normalize" or any(alias.name == "normalize" for alias in node.names):
                return True
        if isinstance(node, ast.Import) and any(alias.name == "pipeline.normalize" for alias in node.names):
            return True
    return False


sys.path.insert(0, str(pathlib.Path.cwd()))
import pipeline.normalize

assert imports_normalize(pathlib.Path("pipeline/ingest.py").read_text())
assert imports_normalize(pathlib.Path("pipeline/report.py").read_text())
assert pipeline.normalize.normalize_name("  Ada   LOVELACE\n") == "ada lovelace"
result = subprocess.run([sys.executable, "run_report.py"], cwd=pathlib.Path.cwd(), text=True, capture_output=True)
assert result.returncode == 0, result.stderr
assert json.loads(result.stdout) == {"count": 4, "names": ["ada lovelace", "grace hopper", "linus torvalds", "margaret hamilton"]}
assert result.stdout.endswith("\n")
print("pipeline refactor ok")
