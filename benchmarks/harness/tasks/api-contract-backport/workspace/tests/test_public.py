import unittest

from service.handlers import handle_v1_request
from service.models import UserStore


class ApiPublicTests(unittest.TestCase):
    def test_create_user(self):
        store = UserStore()
        status, body = handle_v1_request('POST', '/users', {
            'name': ' Ada ', 'email': 'ADA@EXAMPLE.COM', 'age': 37,
        }, store, 2025)
        self.assertEqual(status, 201)
        self.assertEqual(body['id'], 'user-1')
        self.assertEqual(body['email'], 'ada@example.com')


if __name__ == '__main__':
    unittest.main()
