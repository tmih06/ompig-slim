def invoice_cents(subtotal_cents, discount_bp, tax_bp):
    discount = subtotal_cents * discount_bp // 10000
    taxable = subtotal_cents - discount
    tax = (taxable * tax_bp + 5000) // 10000
    return {
        "subtotal_cents": subtotal_cents,
        "discount_cents": discount,
        "tax_cents": tax,
        "total_cents": taxable + tax,
    }
