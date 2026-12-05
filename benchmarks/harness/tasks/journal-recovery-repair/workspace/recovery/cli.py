import argparse
import json

from recovery.engine import recover_journal


def main(argv=None):
    parser = argparse.ArgumentParser()
    parser.add_argument('--journal', required=True)
    parser.add_argument('--out', required=True)
    parser.add_argument('--report', required=True)
    args = parser.parse_args(argv)
    state, report = recover_journal(args.journal)
    with open(args.out, 'w', encoding='utf-8') as handle:
        json.dump({'state': state}, handle, indent=2, sort_keys=True)
        handle.write('\n')
    with open(args.report, 'w', encoding='utf-8') as handle:
        json.dump(report, handle, indent=2, sort_keys=True)
        handle.write('\n')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
