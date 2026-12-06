def valid_sku(sku):
    return isinstance(sku, str) and sku.isupper() and sku.replace("_", "").isalnum()
