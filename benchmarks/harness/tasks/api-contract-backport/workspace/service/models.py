class UserStore:
    def __init__(self):
        self._next_id = 1
        self.users = {}

    def create_v2(self, full_name, email, birth_year):
        identifier = f'user-{self._next_id}'
        self._next_id += 1
        value = {
            'id': identifier,
            'full_name': full_name,
            'contact': {'email': email},
            'birth_year': birth_year,
        }
        self.users[identifier] = value
        return value

    def get(self, identifier):
        return self.users.get(identifier)
