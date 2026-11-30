import json
import pathlib

answer = json.loads(pathlib.Path("answer.json").read_text())
assert sorted(answer) == ["log_file", "request_id", "root_cause"], answer
print("answer schema ok")
