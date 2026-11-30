import time
from concurrent.futures import ThreadPoolExecutor, as_completed


def ready_jobs(jobs, completed):
    completed = set(completed)
    ready = []
    for job in jobs:
        dependencies = job.get('depends_on', [])
        if job['id'] not in completed and all(dep in completed for dep in dependencies):
            ready.append(job)
    return sorted(ready, key=lambda job: (-int(job['priority']), job['submitted_at'], job['id']))


def schedule_order(jobs):
    remaining = {job['id']: job for job in jobs}
    completed = set()
    ordered = []
    while remaining:
        ready = ready_jobs(remaining.values(), completed)
        if not ready:
            raise ValueError('dependency cycle or missing dependency')
        chosen = ready[0]
        ordered.append(chosen)
        completed.add(chosen['id'])
        del remaining[chosen['id']]
    return ordered


def default_runner(job):
    time.sleep(float(job.get('duration_ms', 0)) / 1000.0)
    return {'id': job['id'], 'sequence': job['sequence'], 'status': 'ok'}


def run_jobs(jobs, runner=None, workers=2):
    runner = runner or default_runner
    ordered = schedule_order(jobs)
    with ThreadPoolExecutor(max_workers=workers) as pool:
        futures = [pool.submit(runner, job) for job in ordered]
        return [future.result() for future in as_completed(futures)]
