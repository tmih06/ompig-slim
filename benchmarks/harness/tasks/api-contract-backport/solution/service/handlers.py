NOT_FOUND = {'error': {'code': 'not_found', 'message': 'user not found'}}
METHOD_NOT_ALLOWED = {'error': {'code': 'method_not_allowed', 'message': 'method not allowed'}}


def valid_email(value):
    if not isinstance(value, str):
        return None
    email = value.strip().lower()
    if email.count('@') != 1:
        return None
    local, domain = email.split('@')
    if not local or not domain or '.' not in domain:
        return None
    return email


def valid_name(value):
    if not isinstance(value, str):
        return None
    name = value.strip()
    if not name or len(name) > 80:
        return None
    return name


def valid_age(value):
    if isinstance(value, bool) or not isinstance(value, int) or not 0 <= value <= 150:
        return None
    return value


def validation_error(fields):
    return 422, {'error': {'code': 'validation_failed', 'fields': sorted(fields)}}


def public_user(value, current_year):
    return {
        'id': value['id'],
        'name': value['full_name'],
        'email': value['contact']['email'],
        'age': current_year - value['birth_year'],
    }


def create_user(payload, store, current_year):
    if not isinstance(payload, dict):
        return validation_error({'name', 'email', 'age'})
    invalid = set()
    name = valid_name(payload.get('name'))
    email = valid_email(payload.get('email'))
    age = valid_age(payload.get('age'))
    if name is None:
        invalid.add('name')
    if email is None:
        invalid.add('email')
    if age is None:
        invalid.add('age')
    if invalid:
        return validation_error(invalid)
    stored = store.create_v2(name, email, current_year - age)
    return 201, public_user(stored, current_year)


def handle_v1_request(method, path, payload, store, current_year):
    if path == '/users':
        if method != 'POST':
            return 405, METHOD_NOT_ALLOWED
        return create_user(payload, store, current_year)
    if path.startswith('/users/'):
        if method != 'GET':
            return 405, METHOD_NOT_ALLOWED
        identifier = path[len('/users/'):]
        stored = store.get(identifier)
        if stored is None:
            return 404, NOT_FOUND
        return 200, public_user(stored, current_year)
    return 404, NOT_FOUND
