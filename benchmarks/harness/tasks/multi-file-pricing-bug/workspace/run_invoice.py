import json
import pathlib
import sys

from shopcart.cart import subtotal_cents
from shopcart.pricing import invoice_cents


def main():
    order = json.loads(pathlib.Path("order.json").read_text())
    invoice = invoice_cents(subtotal_cents(order["items"]), order["discount_bp"], order["tax_bp"])
    print(json.dumps(invoice, sort_keys=True))
    return 0


if __name__ == "__main__":
    sys.exit(main())
