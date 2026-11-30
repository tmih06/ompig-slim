import csv


def read_csv_rows(path):
    with open(path, newline='', encoding='utf-8') as handle:
        return list(csv.DictReader(handle))


def migrate_rows(rows):
    raise NotImplementedError('order migration is not implemented')
