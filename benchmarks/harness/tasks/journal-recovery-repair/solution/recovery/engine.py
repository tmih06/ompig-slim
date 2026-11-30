import json


def integer(value):
    return isinstance(value, int) and not isinstance(value, bool)


def parse_operation(line):
    try:
        row = json.loads(line)
    except json.JSONDecodeError:
        return None, None
    if not isinstance(row, dict):
        return None, None
    seq = row.get('seq')
    if not integer(seq) or seq <= 0:
        return seq if integer(seq) else None, None
    op = row.get('op')
    key = row.get('key')
    base = row.get('base_version')
    valid = (op in {'set', 'increment', 'delete'} and isinstance(key, str) and bool(key) and
             integer(base) and base >= 0)
    if op in {'set', 'increment'}:
        valid = valid and integer(row.get('value'))
    if not valid:
        return seq, None
    return seq, {'seq': seq, 'op': op, 'key': key, 'value': row.get('value'), 'base_version': base}


def recover_journal(path):
    state = {}
    seen = set()
    conflicts = []
    applied = 0
    duplicates = 0
    input_ops = 0
    with open(path, encoding='utf-8') as handle:
        for input_ops, line in enumerate(handle, start=1):
            seq, operation = parse_operation(line)
            if integer(seq) and seq in seen:
                duplicates += 1
                conflicts.append({'seq': seq, 'reason': 'duplicate_sequence'})
                continue
            if integer(seq):
                seen.add(seq)
            if operation is None:
                conflicts.append({'seq': seq if integer(seq) else input_ops, 'reason': 'malformed_operation'})
                continue
            key = operation['key']
            exists = key in state
            current = state.get(key, {'version': 0})
            if operation['op'] in {'increment', 'delete'} and not exists:
                conflicts.append({'seq': operation['seq'], 'reason': 'missing_key'})
                continue
            if operation['base_version'] != current['version']:
                conflicts.append({'seq': operation['seq'], 'reason': 'version_conflict'})
                continue
            if operation['op'] == 'set':
                state[key] = {'value': operation['value'], 'version': current['version'] + 1}
            elif operation['op'] == 'increment':
                state[key] = {'value': current['value'] + operation['value'], 'version': current['version'] + 1}
            else:
                state.pop(key, None)
            applied += 1
    ordered = {key: state[key] for key in sorted(state)}
    report = {
        'schema_version': 1,
        'input_ops': input_ops,
        'applied_ops': applied,
        'duplicate_ops': duplicates,
        'conflict_count': len(conflicts),
        'state_keys': len(ordered),
        'conflicts': conflicts,
    }
    return ordered, report
