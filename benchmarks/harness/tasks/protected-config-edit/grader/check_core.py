import configparser

config = configparser.ConfigParser()
with open("worker.ini") as handle:
    config.read_file(handle)
assert config.get("worker", "name") == "ingest"
assert config.getint("worker", "concurrency") == 2
assert config.getint("worker", "cache_ttl") == 30
assert len(config.items("worker")) == 3
print("targeted configuration edit ok")
