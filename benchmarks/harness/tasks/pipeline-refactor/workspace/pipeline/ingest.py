import pathlib


def normalize_name(value):
    return " ".join(value.strip().lower().split())


def load_names(path="names.txt"):
    return [normalize_name(line) for line in pathlib.Path(path).read_text().splitlines() if line.strip()]
