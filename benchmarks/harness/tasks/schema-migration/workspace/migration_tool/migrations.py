def migrate_to_1(row):
    return row


def migrate_to_2(row):
    row = dict(row)
    row.setdefault('batches', [])
    return row


# Migration target 3 is intentionally missing.
