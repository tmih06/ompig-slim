import json
import pathlib
import sys

mode = sys.argv[1]
answer = json.loads(pathlib.Path("answer.json").read_text())
assert sorted(answer) == ["evidence", "incident_id", "root_cause"], answer
if mode == "incident":
    assert answer.get("incident_id") == "INC-2041", answer
elif mode == "cause":
    assert answer.get("root_cause") == "expired TLS certificate", answer
elif mode == "evidence":
    assert answer.get("evidence") == ["incident-beta.md", "operations-log.md"], answer
else:
    raise AssertionError(mode)
print(mode + " ok")
