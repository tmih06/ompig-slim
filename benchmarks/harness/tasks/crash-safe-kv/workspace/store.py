class Conflict(Exception):
    pass


class Store:
    def __init__(self, fs):
        raise NotImplementedError
