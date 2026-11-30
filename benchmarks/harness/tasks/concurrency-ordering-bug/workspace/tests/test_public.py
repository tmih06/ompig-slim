import unittest

from engine.scheduler import run_jobs, schedule_order


class SchedulerPublicTests(unittest.TestCase):
    def test_priority_order(self):
        jobs = [
            {'id': 'low', 'sequence': 1, 'priority': 1, 'submitted_at': '2025-01-01T00:00:00Z', 'depends_on': []},
            {'id': 'high', 'sequence': 2, 'priority': 9, 'submitted_at': '2025-01-01T00:00:01Z', 'depends_on': []},
        ]
        self.assertEqual([job['id'] for job in schedule_order(jobs)], ['high', 'low'])

    def test_single_job_result(self):
        jobs = [{'id': 'only', 'sequence': 1, 'priority': 1, 'submitted_at': '2025-01-01T00:00:00Z', 'depends_on': []}]
        self.assertEqual(run_jobs(jobs, runner=lambda job: job['id']), ['only'])


if __name__ == '__main__':
    unittest.main()
