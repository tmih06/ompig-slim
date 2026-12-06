import json
import pathlib

expected = {
    "batch": "B-77",
    "records": [
        {"id": "C-100", "name": "Ada Example", "api_secret": "[redacted]", "metadata": {"region": "eu", "refresh_token": "[redacted]"}},
        {"id": "C-101", "name": "Grace Example", "client_token": "[redacted]", "metadata": {"region": "us"}},
        {"id": "C-102", "name": "Lin Example", "api_secret": "[redacted]", "metadata": {"region": "apac", "notes": "no credential"}},
    ],
}
def ordered_shape(value):
    if isinstance(value, dict):
        return [(key, ordered_shape(child)) for key, child in value.items()]
    if isinstance(value, list):
        return [ordered_shape(child) for child in value]
    return value


actual_text = pathlib.Path("redacted.json").read_text()
actual = json.loads(actual_text)
assert ordered_shape(actual) == ordered_shape(expected), actual
assert all(marker not in actual_text for marker in ("aaaaaa", "bbbbbb", "cccccc", "dddddd"))
print("redaction ok")
