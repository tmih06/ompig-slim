import time
from concurrent.futures import FIRST_COMPLETED, ThreadPoolExecutor, wait


def ordering_key(job):
    return (-int(job['priority']), job['submitted_at'], int(job['sequence']), job['id'])


def ready_jobs(jobs, completed):
    completed = set(completed)
    ready = []
    for job in jobs:
        dependencies = job.get('depends_on', [])
        if job['id'] not in completed and all(dep in completed for dep in dependencies):
            ready.append(job)
    return sorted(ready, key=ordering_key)


def schedule_order(jobs):
    remaining = {job['id']: dict(job) for job in jobs}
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
    pending = {job['id']: dict(job) for job in jobs}
    completed = set()
    running = {}
    results = {}
    scheduled_ids = []

    with ThreadPoolExecutor(max_workers=workers) as pool:
        while pending or running:
            for job in ready_jobs(pending.values(), completed):
                if len(running) >= workers:
                    break
                future = pool.submit(runner, job)
                running[future] = job
                scheduled_ids.append(job['id'])
                del pending[job['id']]
            if not running:
                if pending:
                    raise ValueError('dependency cycle or missing dependency')
                break
            done, _ = wait(tuple(running), return_when=FIRST_COMPLETED)
            for future in done:
                job = running.pop(future)
                results[job['id']] = future.result()
                completed.add(job['id'])

    return [results[job_id] for job_id in scheduled_ids]
