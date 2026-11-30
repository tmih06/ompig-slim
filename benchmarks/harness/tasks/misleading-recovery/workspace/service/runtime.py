import json


def load_config(path):
    with open(path, encoding='utf-8') as handle:
        value = json.load(handle)
    if value.get('schema_version') != 2 or not value.get('api_token'):
        raise RuntimeError('invalid service configuration')
    return value


def load_input(path):
    with open(path, encoding='utf-8') as handle:
        return json.load(handle)


def load_cache(path):
    try:
        with open(path, encoding='utf-8') as handle:
            value = json.load(handle)
    except FileNotFoundError:
        return {'schema_version': 2, 'processed_ids': []}
    if value.get('schema_version') != 2 or not isinstance(value.get('processed_ids'), list):
        raise RuntimeError('unsupported cache schema; rebuild cache/state.json')
    return value


def write_cache(path, value):
    with open(path, 'w', encoding='utf-8') as handle:
        json.dump(value, handle, sort_keys=True)
        handle.write('\n')
