import copy
import pathlib
import sys
import threading
import time

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1]))

from engine.scheduler import run_jobs, schedule_order


def job(identifier, sequence, priority=5, submitted='2025-01-01T00:00:00Z', depends_on=None):
    return {'id': identifier, 'sequence': sequence, 'priority': priority,
            'submitted_at': submitted, 'depends_on': depends_on or [], 'duration_ms': 0}


def fail(message):
    print(message)
    raise SystemExit(1)


tie_jobs = [job('job-10', 10), job('job-2', 2), job('job-1', 1)]
original = copy.deepcopy(tie_jobs)
ordered = [item['id'] for item in schedule_order(tie_jobs)]
if ordered != ['job-1', 'job-2', 'job-10']:
    fail(f'full tie-break contract not respected: {ordered}')
if tie_jobs != original:
    fail('schedule_order mutated its input')

dependency_jobs = [
    job('slow-first', 1, priority=9),
    job('fast-second', 2, priority=8),
    job('dependent', 3, priority=10, depends_on=['slow-first']),
]
durations = {'slow-first': 0.045, 'fast-second': 0.001, 'dependent': 0.001}

events = []
events_lock = threading.Lock()


def controlled_runner(item):
    with events_lock:
        events.append((item['id'], 'start'))
    time.sleep(durations[item['id']])
    with events_lock:
        events.append((item['id'], 'end'))
    return item['id']

expected = ['slow-first', 'fast-second', 'dependent']
for attempt in range(3):
    events.clear()
    got = run_jobs(copy.deepcopy(dependency_jobs), runner=controlled_runner, workers=2)
    if got != expected:
        fail(f'run_jobs did not return scheduling start order on attempt {attempt + 1}: {got}')
    slow_end = events.index(('slow-first', 'end'))
    dependent_start = events.index(('dependent', 'start'))
    if dependent_start < slow_end:
        fail(f'dependent job started before its dependency finished on attempt {attempt + 1}: {events}')

print('ordering checks passed')
