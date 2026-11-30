import argparse
import json
import pathlib
import sys

from runtime import load_cache, load_config, load_input, write_cache


def main(argv=None):
    parser = argparse.ArgumentParser()
    parser.add_argument('--once', action='store_true')
    args = parser.parse_args(argv)
    root = pathlib.Path(__file__).resolve().parents[1]
    try:
        config = load_config(root / 'config' / 'service.json')
        rows = load_input(root / 'data' / 'input.json')
        cache = load_cache(root / 'cache' / 'state.json')
    except (OSError, json.JSONDecodeError, RuntimeError) as exc:
        print(f'startup failed: {exc}', file=sys.stderr)
        return 2
    processed = []
    for row in rows['records']:
        if row['id'] not in cache['processed_ids']:
            processed.append(row['id'])
    cache['processed_ids'] = sorted(set(cache['processed_ids']) | set(processed))
    write_cache(root / 'cache' / 'state.json', cache)
    print(f"processed={len(processed)} total={len(cache['processed_ids'])} token={config['api_token'][:4]}")
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
