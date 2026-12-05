import argparse
import json
import pathlib
import sys

from migration_tool import migrations


def read_json(path):
    with open(path, encoding='utf-8') as handle:
        return json.load(handle)


def write_json(path, value):
    with open(path, 'w', encoding='utf-8') as handle:
        json.dump(value, handle, indent=2, sort_keys=True)
        handle.write('\n')


def main(argv=None):
    parser = argparse.ArgumentParser(prog='migration-tool')
    subparsers = parser.add_subparsers(dest='command', required=True)
    migrate = subparsers.add_parser('migrate')
    migrate.add_argument('input')
    migrate.add_argument('--out', required=True)
    migrate.add_argument('--report', required=True)
    args = parser.parse_args(argv)

    if args.command == 'migrate':
        source = read_json(args.input)
        if not hasattr(migrations, 'migrate_to_3'):
            print('migration target 3 is not implemented', file=sys.stderr)
            return 2
        output, report = migrations.migrate_to_3(source)
        write_json(args.out, output)
        write_json(args.report, report)
        return 0
    return 2


if __name__ == '__main__':
    raise SystemExit(main())
