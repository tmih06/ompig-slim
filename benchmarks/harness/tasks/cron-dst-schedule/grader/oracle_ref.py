import calendar
import datetime as dt
import functools

MONTHS = {n: i + 1 for i, n in enumerate("JAN FEB MAR APR MAY JUN JUL AUG SEP OCT NOV DEC".split())}
DAYS = {n: i for i, n in enumerate("SUN MON TUE WED THU FRI SAT".split())}
EPOCH = dt.datetime(2000, 1, 1)


def _value(text, names, low, high):
    if text.upper() in names:
        return names[text.upper()]
    if not (text and text.isascii() and text.isdigit()):
        raise ValueError(f"bad value {text!r}")
    value = int(text)
    if not low <= value <= high:
        raise ValueError(f"out of range {text!r}")
    return value


def _plain(item, names, low, high, star_high):
    body, slash, step = item.partition("/")
    if slash:
        if not (step.isascii() and step.isdigit()) or int(step) == 0:
            raise ValueError("bad step")
    if body == "*":
        first, last = low, star_high
    elif "-" in body:
        left, _, right = body.partition("-")
        first, last = _value(left, names, low, high), _value(right, names, low, high)
        if first > last:
            raise ValueError("reversed range")
    else:
        first = _value(body, names, low, high)
        last = max(star_high, first) if slash else first
    return range(first, last + 1, int(step) if slash else 1)


def _number(text, low, high):
    return _value(text, {}, low, high)


@functools.lru_cache(maxsize=None)
def _parse(expr):
    fields = expr.split()
    if len(fields) != 5:
        raise ValueError("need five fields")
    minutes, hours, months = set(), set(), set()
    for text, target, names, low, high in ((fields[0], minutes, {}, 0, 59), (fields[1], hours, {}, 0, 23),
                                          (fields[3], months, MONTHS, 1, 12)):
        for item in text.split(","):
            target.update(_plain(item, names, low, high, high))
    dom, dow = [], []
    for item in fields[2].split(","):
        upper = item.upper()
        if upper == "L":
            dom.append(("last", 0))
        elif upper == "LW":
            dom.append(("lastweekday", 0))
        elif upper.startswith("L-"):
            dom.append(("last", _number(upper[2:], 1, 30)))
        elif upper.endswith("W"):
            dom.append(("near", _number(upper[:-1], 1, 31)))
        else:
            dom.extend(("day", v) for v in _plain(item, {}, 1, 31, 31))
    for item in fields[4].split(","):
        upper = item.upper()
        if "#" in item:
            day, _, nth = item.partition("#")
            dow.append(("nth", _value(day, DAYS, 0, 7) % 7, _number(nth, 1, 5)))
        elif upper.endswith("L"):
            dow.append(("lastdow", _value(upper[:-1], DAYS, 0, 7) % 7, 0))
        else:
            dow.extend(("day", v % 7, 0) for v in _plain(item, DAYS, 0, 7, 6))
    return (tuple(sorted(minutes)), tuple(sorted(hours)), frozenset(months), tuple(dom), tuple(dow),
            not fields[2].startswith("*") and not fields[4].startswith("*"), fields[1].startswith("*"))


def _weekday(date):
    return (date.weekday() + 1) % 7


def _dom_match(items, date):
    size = calendar.monthrange(date.year, date.month)[1]
    for kind, n in items:
        if kind == "day" and date.day == n:
            return True
        if kind == "last" and date.day == size - n:
            return True
        if kind == "lastweekday":
            day = date.replace(day=size)
            while day.weekday() > 4:
                day -= dt.timedelta(days=1)
            if date == day:
                return True
        if kind == "near" and n <= size:
            day = date.replace(day=n)
            if day.weekday() == 5:
                day = day.replace(day=n - 1) if n > 1 else day.replace(day=3)
            elif day.weekday() == 6:
                day = day.replace(day=n + 1) if n < size else day.replace(day=n - 2)
            if date == day:
                return True
    return False


def _dow_match(items, date):
    weekday = _weekday(date)
    size = calendar.monthrange(date.year, date.month)[1]
    for kind, d, k in items:
        if d != weekday:
            continue
        if kind == "day":
            return True
        if kind == "lastdow" and date.day + 7 > size:
            return True
        if kind == "nth" and (date.day - 1) // 7 + 1 == k:
            return True
    return False


def _minute(value):
    return int((value - EPOCH).total_seconds()) // 60


def _transition(year, rule):
    month, week, weekday, clock = rule
    size = calendar.monthrange(year, month)[1]
    matching = [day for day in range(1, size + 1) if _weekday(dt.date(year, month, day)) == weekday]
    day = matching[-1] if week == -1 else matching[week - 1]
    hour, minute = map(int, clock.split(":"))
    return _minute(dt.datetime(year, month, day, hour, minute))


class _Zone:
    def __init__(self, zone):
        self.offset = zone["offset"]
        self.shift = zone.get("dst_shift", 0)
        self.zone = zone
        self.years = {}

    def transitions(self, year):
        found = self.years.get(year)
        if found is None:
            if not self.shift:
                found = (None, None)
            else:
                start = _transition(year, self.zone["dst_start"]) - self.offset
                end = _transition(year, self.zone["dst_end"]) - self.offset - self.shift
                found = (start, end)
            self.years[year] = found
        return found

    def is_dst(self, utc):
        if not self.shift:
            return False
        year = (EPOCH + dt.timedelta(minutes=utc + self.offset)).year
        start, end = self.transitions(year)
        if start < end:
            return start <= utc < end
        return utc >= start or utc < end

    def instants(self, local):
        found = []
        standard = local - self.offset
        if not self.is_dst(standard):
            found.append(standard)
        if self.shift:
            daylight = local - self.offset - self.shift
            if self.is_dst(daylight):
                found.append(daylight)
        return sorted(found)


def next_fires(expr, zone, after, count):
    minutes, hours, months, dom, dow, either, repeat = _parse(expr)
    tz = _Zone(zone)
    after_value = dt.datetime.strptime(after, "%Y-%m-%dT%H:%MZ")
    after_minute = _minute(after_value)
    end_minute = _minute(dt.datetime(after_value.year + 9, 1, 1))
    if count <= 0:
        return []
    day = after_value.date() - dt.timedelta(days=2)
    found = set()
    ordered_limit = None
    while True:
        day_start = _minute(dt.datetime(day.year, day.month, day.day))
        if day_start - 3 * 1440 >= end_minute:
            break
        if ordered_limit is not None and day_start > ordered_limit + 2 * 1440:
            break
        matches = day.month in months
        if matches:
            first, second = _dom_match(dom, day), _dow_match(dow, day)
            matches = (first or second) if either else (first and second)
        if matches:
            for hour in hours:
                for minute in minutes:
                    local = day_start + hour * 60 + minute
                    instants = tz.instants(local)
                    if not instants:
                        probe = local
                        while not tz.instants(probe):
                            probe += 1
                        instants = [tz.instants(probe)[0]]
                    elif not repeat:
                        instants = instants[:1]
                    for instant in instants:
                        if after_minute < instant < end_minute:
                            found.add(instant)
            if ordered_limit is None and len(found) >= count:
                ordered_limit = sorted(found)[count - 1]
        day += dt.timedelta(days=1)
    result = sorted(found)[:count]
    return [(EPOCH + dt.timedelta(minutes=value)).strftime("%Y-%m-%dT%H:%MZ") for value in result]
