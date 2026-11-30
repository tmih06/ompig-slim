import calendar
from datetime import date


def add_month(value):
    month = value.month + 1
    year = value.year
    if month > 12:
        month = 1
        year += 1
    last_day = calendar.monthrange(year, month)[1]
    return date(year, month, min(value.day, last_day))


def monthly_dates(year, month, day, count):
    current = date(year, month, day)
    values = []
    for _ in range(count):
        values.append(current)
        current = add_month(current)
    return values
