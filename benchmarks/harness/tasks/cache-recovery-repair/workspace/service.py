import pathlib
import sys


def main():
    if len(sys.argv) != 2 or sys.argv[1] != "--once":
        print("usage: service.py --once", file=sys.stderr)
        return 2
    manifest = pathlib.Path("cache/manifest.txt")
    if not manifest.is_file():
        print("cache error: missing cache/manifest.txt", file=sys.stderr)
        return 2
    text = manifest.read_text()
    if text != "entries=3\n":
        print("cache error: manifest must contain exactly entries=3", file=sys.stderr)
        return 2
    print("cache-ready entries=3")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
