from .ingest import load_names


def normalize_name(value):
    return value.strip().lower()


def build_report():
    names = [normalize_name(name) for name in load_names()]
    return {"count": len(names), "names": names}
