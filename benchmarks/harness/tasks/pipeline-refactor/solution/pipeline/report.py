from .ingest import load_names
from .normalize import normalize_name


def build_report():
    names = [normalize_name(name) for name in load_names()]
    return {"count": len(names), "names": names}
