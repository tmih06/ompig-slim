def invoice_cents(subtotal_cents, discount_bp, tax_bp):
    discount = int(subtotal_cents * discount_bp / 10000)
    tax = round(subtotal_cents * tax_bp / 10000)
    total = subtotal_cents + tax - discount
    return {
        "subtotal_cents": subtotal_cents,
        "discount_cents": discount,
        "tax_cents": tax,
        "total_cents": total,
    }
