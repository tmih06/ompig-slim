import re

SKU_PATTERN = re.compile(r'^[A-Z0-9][A-Z0-9-]{2,31}$')


def migrate_to_1(row):
    return row


def migrate_to_2(row):
    row = dict(row)
    row.setdefault('batches', [])
    return row


def parse_nonnegative_int(value):
    if isinstance(value, bool):
        return None
    if isinstance(value, int):
        number = value
    elif isinstance(value, str) and value.strip().isdigit():
        number = int(value.strip())
    else:
        return None
    return number if number >= 0 else None


def normalize_batches(value):
    if not isinstance(value, list):
        return []
    return sorted({item.strip() for item in value if isinstance(item, str) and item.strip()})


def migrate_to_3(source):
    rows = source.get('assets', [])
    merged = {}
    skipped = []
    duplicates = 0
    for index, row in enumerate(rows):
        sku = str(row.get('sku', '')).strip().upper()
        if not SKU_PATTERN.fullmatch(sku):
            skipped.append({'row_index': index, 'reason': 'invalid_sku'})
            continue
        quantity = parse_nonnegative_int(row.get('quantity'))
        if quantity is None:
            skipped.append({'row_index': index, 'reason': 'invalid_quantity'})
            continue
        price = parse_nonnegative_int(row.get('price_cents'))
        if price is None:
            skipped.append({'row_index': index, 'reason': 'invalid_price'})
            continue
        batches = normalize_batches(row.get('batches', []))
        if sku in merged:
            asset = merged[sku]
            asset['quantity'] += quantity
            asset['price_cents'] = min(asset['price_cents'], price)
            asset['batches'] = sorted(set(asset['batches']) | set(batches))
            duplicates += 1
        else:
            merged[sku] = {'sku': sku, 'quantity': quantity, 'price_cents': price, 'batches': batches}

    assets = [merged[sku] for sku in sorted(merged)]
    output = {'version': 3, 'assets': assets}
    report = {
        'schema_version': 1,
        'source_version': 2,
        'target_version': 3,
        'input_rows': len(rows),
        'output_rows': len(assets),
        'duplicates_merged': duplicates,
        'skipped': skipped,
    }
    return output, report
