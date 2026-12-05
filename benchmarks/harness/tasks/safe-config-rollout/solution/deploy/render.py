import argparse
import json


def merge(base, overlay):
    if isinstance(base, dict) and isinstance(overlay, dict):
        merged = {}
        for key in sorted(set(base) | set(overlay)):
            if key not in overlay:
                merged[key] = base[key]
            elif overlay[key] is None:
                continue
            elif key in base:
                merged[key] = merge(base[key], overlay[key])
            else:
                merged[key] = overlay[key]
        return merged
    return overlay


def secret_key(key):
    return key in {'token', 'api_key'} or key.startswith('secret_')


def redact(value, prefix='', redacted=None):
    redacted = redacted if redacted is not None else []
    if not isinstance(value, dict):
        return value
    output = {}
    for key in sorted(value):
        path = f'{prefix}.{key}' if prefix else key
        if secret_key(key):
            redacted.append(path)
        else:
            output[key] = redact(value[key], path, redacted)
    return output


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
    merged = merge(base, overlay)
    redacted_paths = []
    config = redact(merged, redacted=redacted_paths)
    percent = config.get('rollout', {}).get('percent')
    if args.environment == 'production' and (isinstance(percent, bool) or not isinstance(percent, int) or not 0 <= percent <= 100):
        parser.error('production rollout.percent must be an integer from 0 through 100')
    plan = {
        'schema_version': 1,
        'environment': args.environment,
        'config': config,
        'redacted_paths': sorted(redacted_paths),
    }
    with open(args.out, 'w', encoding='utf-8') as handle:
        json.dump(plan, handle, indent=2, sort_keys=True)
        handle.write('\n')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
