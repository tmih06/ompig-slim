import json

from pipeline.report import build_report

print(json.dumps(build_report(), separators=(",", ":")))
