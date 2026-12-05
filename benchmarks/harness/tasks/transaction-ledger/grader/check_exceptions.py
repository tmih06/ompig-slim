import json
import pathlib

expected = {"exceptions": [
    {"tx_id": "T004", "reason": "unsupported currency"},
    {"tx_id": "T005", "reason": "invalid amount"},
]}
actual = json.loads(pathlib.Path("exceptions.json").read_text())
assert actual == expected, actual
print("exceptions ok")
