import csv
import re
from datetime import datetime

ORDER_ID = re.compile(r'^ord-[a-z0-9][a-z0-9-]{0,30}$')
SKU = re.compile(r'^[A-Z0-9][A-Z0-9-]{1,31}$')
STATUSES = {'placed', 'paid', 'fulfilled', 'cancelled'}


def read_csv_rows(path):
    with open(path, newline='', encoding='utf-8') as handle:
        return list(csv.DictReader(handle))


def valid_email(value):
    if value.count('@') != 1:
        return False
    local, domain = value.split('@')
    return bool(local) and bool(domain) and '.' in domain


def integer_text(value, positive):
    text = str(value).strip()
    if not text or not text.isdigit():
        return None
    number = int(text)
    if positive and number <= 0:
        return None
    return number


def valid_created_at(value):
    try:
        parsed = datetime.strptime(value, '%Y-%m-%dT%H:%M:%SZ')
    except ValueError:
        return False
    return parsed.strftime('%Y-%m-%dT%H:%M:%SZ') == value


def normalize_and_validate(index, row):
    order_id = row['order_id'].strip()
    email = row['customer_email'].strip().lower()
    sku = row['sku'].strip().upper()
    status = row['status'].strip().lower()
    created_at = row['created_at'].strip()
    quantity = integer_text(row['quantity'], positive=True)
    price = integer_text(row['unit_price_cents'], positive=False)
    reason = None
    if not ORDER_ID.fullmatch(order_id):
        reason = 'invalid_order_id'
    elif not valid_email(email):
        reason = 'invalid_email'
    elif not SKU.fullmatch(sku):
        reason = 'invalid_sku'
    elif quantity is None:
        reason = 'invalid_quantity'
    elif price is None:
        reason = 'invalid_price'
    elif status not in STATUSES:
        reason = 'invalid_status'
    elif not valid_created_at(created_at):
        reason = 'invalid_created_at'
    if reason:
        return None, {'row_index': index, 'order_id': order_id, 'reason': reason}
    return {
        'row_index': index,
        'order_id': order_id,
        'customer_email': email,
        'sku': sku,
        'quantity': quantity,
        'unit_price_cents': price,
        'status': status,
        'created_at': created_at,
    }, None


def migrate_rows(rows):
    exceptions = []
    valid_rows = []
    for index, row in enumerate(rows):
        normalized, exception = normalize_and_validate(index, row)
        if exception:
            exceptions.append(exception)
        else:
            valid_rows.append(normalized)

    groups = {}
    for row in valid_rows:
        groups.setdefault(row['order_id'], []).append(row)

    accepted = []
    conflicted_indexes = set()
    for order_id, group in groups.items():
        first = group[0]
        shared = (first['customer_email'], first['status'], first['created_at'])
        if any((row['customer_email'], row['status'], row['created_at']) != shared for row in group):
            for row in group:
                conflicted_indexes.add(row['row_index'])
                exceptions.append({'row_index': row['row_index'], 'order_id': order_id, 'reason': 'conflicting_order_rows'})
            continue
        lines = {}
        for row in group:
            existing = lines.get(row['sku'])
            if existing is None:
                lines[row['sku']] = {'quantity': row['quantity'], 'sku': row['sku'], 'unit_price_cents': row['unit_price_cents']}
            else:
                existing['quantity'] += row['quantity']
                existing['unit_price_cents'] = min(existing['unit_price_cents'], row['unit_price_cents'])
        accepted.append({
            'created_at': first['created_at'],
            'customer_email': first['customer_email'],
            'lines': [lines[sku] for sku in sorted(lines)],
            'order_id': order_id,
            'status': first['status'],
        })

    accepted.sort(key=lambda row: row['order_id'])
    exceptions.sort(key=lambda row: row['row_index'])
    report = {
        'schema_version': 1,
        'total_rows': len(rows),
        'valid_orders': len(accepted),
        'exception_count': len(exceptions),
        'exceptions': exceptions,
    }
    return accepted, report
