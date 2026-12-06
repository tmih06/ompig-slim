import pathlib

from .normalize import normalize_name


def load_names(path="names.txt"):
    return [normalize_name(line) for line in pathlib.Path(path).read_text().splitlines() if line.strip()]
