import json
import pathlib
import sys


def main():
    if len(sys.argv) != 2 or sys.argv[1] != "--once":
        print("usage: service.py --once", file=sys.stderr)
        return 2
    config = json.loads(pathlib.Path("config.json").read_text())
    workers = config.get("worker_count")
    delay = config.get("retry_delay_ms")
    mode = config.get("mode")
    if not isinstance(workers, int) or workers < 1:
        print("config error: worker_count must be a positive integer", file=sys.stderr)
        return 2
    if not isinstance(delay, int) or delay < 1:
        print("config error: retry_delay_ms must be a positive integer", file=sys.stderr)
        return 2
    if mode != "incremental":
        print("config error: mode must be incremental", file=sys.stderr)
        return 2
    state = pathlib.Path("data/state.txt").read_text().strip()
    pending = pathlib.Path("data/pending.txt").read_text().splitlines()
    print(f"processed={len([line for line in pending if line.strip()])} state={state}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
