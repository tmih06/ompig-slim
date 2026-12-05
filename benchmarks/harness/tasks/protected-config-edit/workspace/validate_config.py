import configparser
import sys

config = configparser.ConfigParser()
config.read("worker.ini")
if config.getint("worker", "cache_ttl", fallback=0) != 30:
    print("cache_ttl must be 30", file=sys.stderr)
    raise SystemExit(1)
print("configuration valid")
