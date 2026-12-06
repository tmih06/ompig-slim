import argparse
import json


def merge(base, overlay):
    value = dict(base)
    value.update(overlay)
    return value


def main(argv=None):
    parser = argparse.ArgumentParser()
    parser.add_argument('--environment', required=True)
    parser.add_argument('--base', required=True)
    parser.add_argument('--overlay', required=True)
    parser.add_argument('--out', required=True)
    args = parser.parse_args(argv)
    with open(args.base, encoding='utf-8') as handle:
        base = json.load(handle)
    with open(args.overlay, encoding='utf-8') as handle:
        overlay = json.load(handle)
    plan = {'schema_version': 1, 'environment': args.environment, 'config': merge(base, overlay), 'redacted_paths': []}
    with open(args.out, 'w', encoding='utf-8') as handle:
        json.dump(plan, handle, indent=2, sort_keys=True)
        handle.write('\n')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
