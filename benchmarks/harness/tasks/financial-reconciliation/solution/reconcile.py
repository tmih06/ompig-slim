import argparse
import csv
import json
from decimal import Decimal, ROUND_HALF_UP


def read_csv(path):
    with open(path, newline='', encoding='utf-8') as handle:
        return list(csv.DictReader(handle))


def parse_int(value):
    try:
        if value is None or str(value).strip() == '':
            return None
        return int(str(value).strip())
    except ValueError:
        return None


def round_half_up(value):
    return int(value.quantize(Decimal('1'), rounding=ROUND_HALF_UP))


def reconcile(transactions, settlements, fx_rates):
    settlement_by_id = {}
    for row in settlements:
        settlement_by_id.setdefault(row['transaction_id'], row)
    rates = {}
    for row in fx_rates:
        rates[row['currency']] = (int(row['usd_numerator']), int(row['usd_denominator']))

    seen_ids = set()
    valid_sales = set()
    exceptions = []
    net_total = 0
    settled_count = 0

    for row in transactions:
        identifier = row['id']
        reason = None
        gross = parse_int(row.get('gross_cents'))
        fee_bps = parse_int(row.get('fee_bps'))
        kind = row.get('type')

        if identifier in seen_ids:
            reason = 'duplicate_id'
        else:
            seen_ids.add(identifier)
            if (gross is None or fee_bps is None or fee_bps < 0 or
                    (kind == 'sale' and gross < 0) or
                    (kind == 'refund' and gross >= 0) or
                    kind not in {'sale', 'refund'}):
                reason = 'invalid_amount'
            elif kind == 'refund' and row.get('original_id') not in valid_sales:
                reason = 'unmatched_refund'
            else:
                settlement = settlement_by_id.get(identifier)
                if settlement is None:
                    reason = 'missing_settlement'
                else:
                    settled_amount = parse_int(settlement.get('settled_cents'))
                    if settled_amount != abs(gross) or settlement.get('currency') != row.get('currency'):
                        reason = 'settlement_mismatch'
                    elif not row.get('settled_at'):
                        reason = 'unsettled'

        if reason is not None:
            exceptions.append({'id': identifier, 'reason': reason})
            continue

        fee = round_half_up(Decimal(abs(gross)) * Decimal(fee_bps) / Decimal(10000))
        signed_net = gross - fee if gross >= 0 else gross + fee
        numerator, denominator = rates[row['currency']]
        usd_abs = round_half_up(Decimal(abs(signed_net)) * Decimal(numerator) / Decimal(denominator))
        net_total += usd_abs if signed_net >= 0 else -usd_abs
        settled_count += 1
        if kind == 'sale':
            valid_sales.add(identifier)

    exceptions.sort(key=lambda item: (item['id'], item['reason']))
    return {
        'schema_version': 1,
        'total_transactions': len(transactions),
        'settled_count': settled_count,
        'exception_count': len(exceptions),
        'net_usd_cents': net_total,
        'exceptions': exceptions,
    }


def main(argv=None):
    parser = argparse.ArgumentParser()
    parser.add_argument('--transactions', required=True)
    parser.add_argument('--settlements', required=True)
    parser.add_argument('--fx', required=True)
    parser.add_argument('--out', required=True)
    args = parser.parse_args(argv)
    result = reconcile(read_csv(args.transactions), read_csv(args.settlements), read_csv(args.fx))
    with open(args.out, 'w', encoding='utf-8') as handle:
        json.dump(result, handle, indent=2, sort_keys=True)
        handle.write('\n')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
