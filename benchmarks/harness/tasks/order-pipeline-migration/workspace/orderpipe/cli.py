import argparse
import json

from orderpipe.migration import migrate_rows, read_csv_rows


def main(argv=None):
    parser = argparse.ArgumentParser()
    parser.add_argument('--input', required=True)
    parser.add_argument('--out', required=True)
    parser.add_argument('--exceptions', required=True)
    args = parser.parse_args(argv)
    orders, report = migrate_rows(read_csv_rows(args.input))
    with open(args.out, 'w', encoding='utf-8') as handle:
        for order in orders:
            handle.write(json.dumps(order, ensure_ascii=False, sort_keys=True, separators=(',', ':')) + '\n')
    with open(args.exceptions, 'w', encoding='utf-8') as handle:
        json.dump(report, handle, indent=2, sort_keys=True)
        handle.write('\n')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
