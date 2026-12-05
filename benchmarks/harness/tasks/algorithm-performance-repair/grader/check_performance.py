import pathlib
import sys
import time

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1]))
from streamclean.dedupe import dedupe_records

rows = [
    {'tenant': f'tenant-{index % 17}', 'external_id': f'id-{index}', 'version': 1, 'payload': 'x'}
    for index in range(20000)
]
start = time.perf_counter()
got = dedupe_records(rows)
elapsed = time.perf_counter() - start
if len(got) != 20000:
    print('performance fixture length mismatch')
    raise SystemExit(1)
if elapsed > 0.5:
    print(f'dedupe is not linear enough for 20000 rows: {elapsed:.3f}s')
    raise SystemExit(1)
print(f'dedupe performance passed in {elapsed:.3f}s')
