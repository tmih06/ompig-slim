import csv
import json
import pathlib
import sys
from decimal import Decimal, InvalidOperation

VALID_STATUSES = {"shipped", "cancelled"}


def invalid(line_number):
    print(f"invalid row {line_number}", file=sys.stderr)
    raise SystemExit(2)


def main():
    if len(sys.argv) != 3:
        print("usage: summary.py INPUT.csv OUTPUT.json", file=sys.stderr)
        return 2
    source = pathlib.Path(sys.argv[1])
    output = pathlib.Path(sys.argv[2])
    shipped_count = 0
    total = Decimal("0")
    regions = {}
    with source.open(newline="") as handle:
        reader = csv.DictReader(handle)
        for line_number, row in enumerate(reader, start=2):
            status = row.get("status", "")
            if status not in VALID_STATUSES:
                invalid(line_number)
            try:
                amount = Decimal(row.get("amount", ""))
            except InvalidOperation:
                invalid(line_number)
            if status == "shipped":
                shipped_count += 1
                total += amount
                region = row.get("region", "")
                regions[region] = regions.get(region, Decimal("0")) + amount
    payload = {
        "shipped_count": shipped_count,
        "total_shipped": f"{total:.2f}",
        "regions": {region: f"{regions[region]:.2f}" for region in sorted(regions)},
    }
    output.write_text(json.dumps(payload, indent=2) + "\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
