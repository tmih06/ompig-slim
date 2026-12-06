import json
import pathlib
import subprocess
import sys

sys.path.insert(0, str(pathlib.Path.cwd()))
from shopcart.pricing import invoice_cents

assert invoice_cents(11495, 1000, 825) == {
    "subtotal_cents": 11495,
    "discount_cents": 1149,
    "tax_cents": 854,
    "total_cents": 11200,
}
assert invoice_cents(101, 0, 500) == {
    "subtotal_cents": 101,
    "discount_cents": 0,
    "tax_cents": 5,
    "total_cents": 106,
}
assert invoice_cents(999, 333, 725)["tax_cents"] == 70
assert invoice_cents(100, 10000, 0)["total_cents"] == 0
result = subprocess.run([sys.executable, "run_invoice.py"], cwd=pathlib.Path.cwd(), text=True, capture_output=True)
assert result.returncode == 0, result.stderr
assert json.loads(result.stdout)["total_cents"] == 11200
print("invoice arithmetic ok")
