def key_for(record):
    return (record['tenant'], record['external_id'])


def dedupe_records(records):
    result = []
    for record in records:
        key = key_for(record)
        replaced = False
        for index, existing in enumerate(result):
            if key_for(existing) == key:
                if int(record['version']) > int(existing['version']):
                    result[index] = dict(record)
                replaced = True
                break
        if not replaced:
            result.append(dict(record))
    return result
