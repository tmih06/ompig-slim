import copy
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1]))
from streamclean.dedupe import dedupe_records

rows = [
    {'tenant': 'a', 'external_id': '1', 'version': 1, 'payload': 'a1-old'},
    {'tenant': 'b', 'external_id': '1', 'version': 1, 'payload': 'b1'},
    {'tenant': 'a', 'external_id': '2', 'version': 1, 'payload': 'a2'},
    {'tenant': 'a', 'external_id': '1', 'version': 3, 'payload': 'a1-new'},
    {'tenant': 'a', 'external_id': '1', 'version': 3, 'payload': 'a1-tie-later'},
]
original = copy.deepcopy(rows)
got = dedupe_records(rows)
expected = [
    {'tenant': 'a', 'external_id': '1', 'version': 3, 'payload': 'a1-tie-later'},
    {'tenant': 'b', 'external_id': '1', 'version': 1, 'payload': 'b1'},
    {'tenant': 'a', 'external_id': '2', 'version': 1, 'payload': 'a2'},
]
if got != expected:
    print('dedupe semantics mismatch:', got)
    raise SystemExit(1)
if rows != original:
    print('dedupe mutated input')
    raise SystemExit(1)
print('dedupe correctness passed')
