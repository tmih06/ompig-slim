import pathlib

from engine.loader import load_jobs
from engine.scheduler import run_jobs
from engine.writer import write_results


def main():
    root = pathlib.Path(__file__).parent
    jobs = load_jobs(root / 'jobs.jsonl')
    results = run_jobs(jobs)
    output = root / 'output' / 'batch-results.jsonl'
    output.parent.mkdir(exist_ok=True)
    write_results(output, results)
    print(f'wrote {len(results)} results')


if __name__ == '__main__':
    main()
