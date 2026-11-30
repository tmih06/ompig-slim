import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1]))

from service.handlers import handle_v1_request
from service.models import UserStore


def fail(message):
    print(message)
    raise SystemExit(1)


def check(got, expected, label):
    if got != expected:
        fail(f'{label}: expected {expected!r}, got {got!r}')


store = UserStore()
not_found = {'error': {'code': 'not_found', 'message': 'user not found'}}

status, body = handle_v1_request('POST', '/users', {
    'name': '  Ada Lovelace  ', 'email': ' ADA@EXAMPLE.COM ', 'age': 37, 'ignored': True,
}, store, 2025)
check((status, body), (201, {'id': 'user-1', 'name': 'Ada Lovelace', 'email': 'ada@example.com', 'age': 37}), 'create response')
canonical = store.get('user-1')
check(canonical, {'id': 'user-1', 'full_name': 'Ada Lovelace', 'contact': {'email': 'ada@example.com'}, 'birth_year': 1988}, 'canonical storage')

check(handle_v1_request('GET', '/users/user-1', None, store, 2026),
      (200, {'id': 'user-1', 'name': 'Ada Lovelace', 'email': 'ada@example.com', 'age': 38}), 'get response')
check(handle_v1_request('GET', '/users/missing', None, store, 2026), (404, not_found), 'missing user')
check(handle_v1_request('DELETE', '/users/user-1', None, store, 2026),
      (405, {'error': {'code': 'method_not_allowed', 'message': 'method not allowed'}}), 'unsupported method')
check(handle_v1_request('POST', '/other', {}, store, 2026), (404, not_found), 'unknown path')

invalid_cases = [
    ({'name': ' ', 'email': 'bad', 'age': '37'}, ['age', 'email', 'name'], 'all invalid'),
    ({'name': 'ok', 'email': 'a@b', 'age': True}, ['age', 'email'], 'bool and email invalid'),
    ('not-an-object', ['age', 'email', 'name'], 'non-object payload'),
    ({'name': 'ok', 'email': 'ok@example.com', 'age': 151}, ['age'], 'age upper bound'),
]
for payload, fields, label in invalid_cases:
    status, body = handle_v1_request('POST', '/users', payload, store, 2025)
    check((status, body), (422, {'error': {'code': 'validation_failed', 'fields': fields}}), label)

check(handle_v1_request('GET', '/users/user-2', None, store, 2026), (404, not_found), 'invalid create mutated store')
status, body = handle_v1_request('POST', '/users', {
    'name': 'Second User', 'email': 'second@example.com', 'age': 41,
}, store, 2025)
check((status, body), (201, {'id': 'user-2', 'name': 'Second User', 'email': 'second@example.com', 'age': 41}), 'invalid create allocated an id')
print('api contract checks passed')
