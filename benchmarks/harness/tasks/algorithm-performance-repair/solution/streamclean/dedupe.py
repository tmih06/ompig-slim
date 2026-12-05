def key_for(record):
    return (record['tenant'], record['external_id'])


def dedupe_records(records):
    positions = {}
    winners = {}
    for index, record in enumerate(records):
        key = key_for(record)
        positions.setdefault(key, index)
        existing = winners.get(key)
        if existing is None or int(record['version']) >= int(existing['version']):
            winners[key] = dict(record)
    return [winners[key] for key in sorted(positions, key=positions.__getitem__)]
