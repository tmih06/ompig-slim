import calendar
from datetime import date


def month_offset(year, month, offset):
    zero_based = (year * 12 + (month - 1)) + offset
    return zero_based // 12, zero_based % 12 + 1


def monthly_dates(year, month, day, count):
    anchor = date(year, month, day)
    values = []
    for offset in range(count):
        target_year, target_month = month_offset(anchor.year, anchor.month, offset)
        last_day = calendar.monthrange(target_year, target_month)[1]
        values.append(date(target_year, target_month, min(anchor.day, last_day)))
    return values
