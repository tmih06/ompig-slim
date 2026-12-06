import os
import random
import signal
import sys

sys.path.insert(0, os.getcwd())
import cron
import oracle_ref as ref

NORTH = {"offset": -300, "dst_shift": 60, "dst_start": [3, 2, 0, "02:00"], "dst_end": [11, 1, 0, "02:00"]}
EUROPE = {"offset": 60, "dst_shift": 60, "dst_start": [3, -1, 0, "02:00"], "dst_end": [10, -1, 0, "03:00"]}
SOUTH = {"offset": 600, "dst_shift": 60, "dst_start": [10, 1, 0, "02:00"], "dst_end": [4, 1, 0, "03:00"]}
HALF = {"offset": 630, "dst_shift": 30, "dst_start": [10, 1, 0, "02:00"], "dst_end": [4, 1, 0, "02:00"]}
ZONES = [{"offset": 0}, {"offset": 345}, {"offset": -720}, NORTH, EUROPE, SOUTH, HALF]


def compare(expr, zone, after, count):
    wanted = ref.next_fires(expr, zone, after, count)
    actual = cron.next_fires(expr, zone, after, count)
    if actual != wanted:
        sys.exit(f"next_fires({expr!r}, {zone}, {after!r}, {count}) = {actual}, expected {wanted}"[:2000])


def moment(rng):
    return f"{rng.randint(2023, 2032)}-{rng.randint(1, 12):02d}-{rng.randint(1, 28):02d}T{rng.randint(0, 23):02d}:{rng.randint(0, 59):02d}Z"


def field(rng, low, high, names=()):
    def value(v):
        return names[v - (low if low else 0)] if names and v - low < len(names) and rng.random() < 0.3 else str(v)

    kind = rng.randrange(7)
    a, b = sorted(rng.sample(range(low, high + 1), 2))
    if kind == 0:
        return "*"
    if kind == 1:
        return f"*/{rng.randint(1, 7)}"
    if kind == 2:
        return f"{value(a)}-{value(b)}"
    if kind == 3:
        return f"{value(a)}-{value(b)}/{rng.randint(1, 5)}"
    if kind == 4:
        return f"{value(a)}/{rng.randint(1, 9)}"
    if kind == 5:
        return f"{value(a)},{value(b)}"
    return value(a)


MONTH_NAMES = "JAN feb Mar APR MAY JUN JUL AUG SEP OCT NOV DEC".split()
DAY_NAMES = "SUN mon Tue WED THU FRI SAT".split()


def check_fields():
    rng = random.Random(5)
    for _ in range(700):
        expr = " ".join([field(rng, 0, 59), field(rng, 0, 23), field(rng, 1, 31), field(rng, 1, 12, MONTH_NAMES),
                         field(rng, 0, 7, DAY_NAMES)])
        compare(expr, {"offset": rng.choice([0, 60, -210])}, moment(rng), 6)
    for expr in ["* * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *", "* * * * 8", "5-1 * * * *",
                 "*/0 * * * *", "1,,2 * * * *", "* * * FOO *", "* * L-31 * *", "* * 32W * *", "* * * * 1#6",
                 "* * * * 1#0", "L * * * *", "* * * L *", "-1 * * * *", "* * * * *  *"]:
        try:
            cron.next_fires(expr, {"offset": 0}, "2025-01-01T00:00Z", 1)
        except ValueError:
            continue
        sys.exit(f"{expr!r} was accepted")


def check_calendar():
    rng = random.Random(6)
    doms = ["L", "L-1", "L-3", "L-29", "LW", "1W", "15W", "31W", "29W", "30W", "*", "*/2", "13", "29", "31", "1,L", "1-7"]
    dows = ["*", "5L", "FRIL", "0L", "7L", "1#1", "2#3", "SUN#5", "7#2", "MON", "5-7", "*/3", "1,5L", "FRI"]
    for dom in doms:
        for dow in dows:
            compare(f"0 12 {dom} * {dow}", {"offset": 0}, moment(rng), 8)
    for expr in ["0 0 29 2 *", "0 0 30 2 *", "0 0 31W 4,6 *", "0 0 * 2 1#5", "0 0 L-29 2 *", "0 0 29 2 MON", "0 0 29 2 */7"]:
        compare(expr, {"offset": 0}, "2025-01-01T00:00Z", 5)


def around_transitions(rng, zone):
    for year in (2025, 2027, 2030):
        for rule in (zone["dst_start"], zone["dst_end"]):
            month = rule[0]
            start_day = {1: 1, 2: 8, 3: 15, 4: 22, -1: 25}[rule[1]]
            base = ref.dt.datetime(year, month, 1) + ref.dt.timedelta(days=start_day - 3)
            for _ in range(4):
                yield (base + ref.dt.timedelta(minutes=rng.randrange(0, 12 * 1440))).strftime("%Y-%m-%dT%H:%MZ")
        for rule in (zone["dst_start"], zone["dst_end"]):
            transition = ref._transition(year, rule) - zone["offset"]
            for delta in (-121, -90, -61, -60, -31, -30, -1, 0, 1, 29, 30, 59, 60):
                yield (ref.EPOCH + ref.dt.timedelta(minutes=transition + delta)).strftime("%Y-%m-%dT%H:%MZ")


def check_dst():
    rng = random.Random(7)
    exprs = ["*/15 * * * *", "30 2 * * *", "0,30 1,2,3 * * *", "*/20 */1 * * *", "30 */2 * * *", "0 2 * * *",
             "0 3 * * *", "15,45 2 * * *", "59 1 * * *", "0 1 * * *", "*/7 2-3 * * *", "30 *  * * SUN", "0-59 2 * * *"]
    for zone in (NORTH, EUROPE, SOUTH, HALF):
        for after in around_transitions(rng, zone):
            compare(rng.choice(exprs), zone, after, 7)


def check_performance():
    rng = random.Random(8)
    exprs = ["0 0 29 2 *", "0 0 30 2 *", "0 12 31 4 *", "* * 31 11 *", "0 0 1 1 *", "30 2 * * 0#5", "* * * * *", "5 4 L * *"]
    results = []
    for _ in range(1000):
        results.append((rng.choice(exprs), rng.choice(ZONES), moment(rng)))
    answers = [cron.next_fires(e, z, a, 5) for e, z, a in results]
    signal.alarm(0)
    for (e, z, a), answer in list(zip(results, answers))[::25]:
        if answer != ref.next_fires(e, z, a, 5):
            sys.exit(f"wrong answer in performance set for {e!r} {z} {a}")


if __name__ == "__main__":
    limits = {"fields": 60, "calendar": 60, "dst": 60, "performance": 20}
    group = sys.argv[1]
    signal.signal(signal.SIGALRM, lambda *_: sys.exit("time budget exceeded"))
    signal.alarm(limits[group])
    {"fields": check_fields, "calendar": check_calendar, "dst": check_dst, "performance": check_performance}[group]()
