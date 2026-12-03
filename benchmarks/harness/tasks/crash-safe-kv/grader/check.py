import os
import random
import signal
import sys

sys.path.insert(0, os.getcwd())
# The grader trusts only its own copy of the filesystem.
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import importlib.util

spec = importlib.util.spec_from_file_location("simfs", os.path.join(os.path.dirname(os.path.abspath(__file__)), "simfs.py"))
simfs = importlib.util.module_from_spec(spec)
spec.loader.exec_module(simfs)
sys.modules["simfs"] = simfs
import store

KEYS = ["a", "b", "c", "", "k\n1", "\x00z", "\U0001f600", "long" * 20]


def fail(message):
    sys.exit(message[:2000])


def value(rng):
    return rng.choice(["", "v", "line\nbreak", "\x00\x00\x00", "\U0001f680x", "z" * rng.randint(1, 300), str(rng.random()), '{"a":1}'])


def writes(rng):
    return {key: (None if rng.random() < 0.2 else value(rng)) for key in rng.sample(KEYS, rng.randint(1, 3))}


def apply(model, change):
    result = dict(model)
    for key, item in change.items():
        if item is None:
            result.pop(key, None)
        else:
            result[key] = item
    return result


def state(instance):
    keys = instance.keys()
    if keys != sorted(keys):
        fail("keys() is not sorted")
    return {key: instance.get(key) for key in keys}


def check_basics():
    rng = random.Random(1)
    fs = simfs.SimFS()
    s = store.Store(fs)
    model = {}
    for step in range(600):
        change = writes(rng)
        s.commit(change)
        model = apply(model, change)
        if step % 37 == 0:
            s.compact()
        if step % 53 == 0:
            s = store.Store(fs)
        if state(s) != model or any(s.get(k) != model.get(k) for k in KEYS):
            fail(f"state diverged at step {step}")


def check_transactions():
    for seed in range(150):
        rng = random.Random(seed)
        s = store.Store(simfs.SimFS())
        model, version, modified, open_txns = {}, 0, {}, []
        for step in range(80):
            roll = rng.random()
            if roll < 0.15 and len(open_txns) < 4:
                open_txns.append({"t": s.begin(), "snap": dict(model), "start": version, "reads": set(), "writes": {}})
            elif roll < 0.3:
                change = writes(rng)
                if rng.random() < 0.2:
                    key = rng.choice(KEYS)
                    change = {key: model.get(key)}
                s.commit(change)
                version += 1
                model = apply(model, change)
                modified.update({k: version for k in change})
            elif roll < 0.35:
                s.compact()
            elif open_txns:
                item = rng.choice(open_txns)
                action = rng.choice(["get", "get", "put", "delete", "commit", "abort"])
                key = rng.choice(KEYS[:4])
                t = item["t"]
                if action == "get":
                    if key in item["writes"]:
                        wanted = item["writes"][key]
                    else:
                        wanted = item["snap"].get(key)
                        item["reads"].add(key)
                    got = t.get(key)
                    if got != wanted:
                        fail(f"seed {seed} step {step}: snapshot read {key!r} = {got!r}, expected {wanted!r}")
                elif action == "put":
                    item["writes"][key] = value(rng)
                    t.put(key, item["writes"][key])
                elif action == "delete":
                    item["writes"][key] = None
                    t.delete(key)
                else:
                    open_txns.remove(item)
                    if action == "abort":
                        t.abort()
                    else:
                        touched = item["reads"] | set(item["writes"])
                        conflict = bool(item["writes"]) and any(modified.get(k, 0) > item["start"] for k in touched)
                        try:
                            t.commit()
                            if conflict:
                                fail(f"seed {seed} step {step}: expected Conflict")
                            if item["writes"]:
                                version += 1
                                model = apply(model, item["writes"])
                                modified.update({k: version for k in item["writes"]})
                        except store.Conflict:
                            if not conflict:
                                fail(f"seed {seed} step {step}: unexpected Conflict")
                    for use in (lambda: t.get("a"), lambda: t.put("a", "1"), t.commit, t.abort, lambda: t.delete("a")):
                        try:
                            use()
                        except RuntimeError:
                            continue
                        fail(f"seed {seed} step {step}: finished transaction stayed usable")
            if state(s) != model:
                fail(f"seed {seed} step {step}: committed state wrong")


def script(seed, length):
    rng = random.Random(seed)
    steps = []
    for _ in range(length):
        steps.append(("compact", None) if rng.random() < 0.15 else ("commit", writes(rng)))
    return steps


def run(fs, steps, model):
    """Run until a crash. Return (completed state, state if the in-flight commit survived)."""
    pending = model
    try:
        s = store.Store(fs)
        if state(s) != model:
            fail("open without a crash changed state")
        for kind, change in steps:
            if kind == "compact":
                s.compact()
            else:
                pending = apply(model, change)
                s.commit(change)
                model = pending
    except simfs.Crash:
        return model, pending
    return model, model


def survive(fs, allowed, seed, mode, context):
    survivor = fs.crash(seed=seed, mode=mode)
    try:
        s = store.Store(survivor)
        seen = state(s)
    except Exception as exc:  # any failure to recover is a failure of the store
        fail(f"{context}: recovery raised {exc!r}")
    if seen not in allowed:
        fail(f"{context}: recovered state is not one of the allowed states")
    return survivor, seen


def total_operations(steps, fs, model):
    probe = fs.crash(mode="keep")
    run(probe, steps, model)
    return probe.operations


def check_crash():
    for seed in range(12):
        steps = script(seed, 10)
        total = total_operations(steps, simfs.SimFS(), {})
        for point in range(total + 1):
            fs = simfs.SimFS()
            fs.crash_at = point
            done, pending = run(fs, steps, {})
            for index, mode in enumerate(["lose", "keep", "torn", "torn", "random", "random", "random"]):
                survive(fs, [done, pending], seed * 1000 + point + index, mode, f"seed {seed} crash at op {point} ({mode})")


def check_repeated():
    for seed in range(500):
        rng = random.Random(1000 + seed)
        fs, model = simfs.SimFS(), {}
        for round_number in range(5):
            steps = script(seed * 10 + round_number, rng.randint(1, 5))
            if rng.random() < 0.7:
                fs.crash_at = rng.randint(0, total_operations(steps, fs, model) + 1)
            done, pending = run(fs, steps, model)
            allowed = [done, pending]
            mode = rng.choice(["lose", "keep", "torn", "torn", "random", "random"])
            context = f"seed {seed} round {round_number} ({mode})"
            survivor = fs.crash(seed=seed + round_number, mode=mode)
            # Sometimes crash again while the store is still recovering.
            while rng.random() < 0.5:
                survivor.crash_at = rng.randint(0, 6)
                try:
                    allowed = [state(store.Store(survivor))]
                except simfs.Crash:
                    pass
                survivor = survivor.crash(seed=rng.randrange(10**9), mode=rng.choice(["lose", "torn", "random", "keep"]))
            fs, model = survive(survivor, allowed, rng.randrange(10**9), "keep", context)
            fs, model = survive(fs, [model], rng.randrange(10**9), rng.choice(["lose", "torn", "random"]), context + " after observed")


def live_bound(model):
    return 2 * sum(len(k.encode()) + len(v.encode()) + 32 for k, v in model.items()) + 4096


def size_check(fs, instance, context):
    instance.compact()
    names = fs.list()
    size = sum(len(fs.read(name)) for name in names)
    if len(names) > 3 or size > live_bound(state(instance)):
        fail(f"{context}: {len(names)} files, {size} bytes after compact (bound {live_bound(state(instance))})")


def check_space():
    rng = random.Random(3)
    fs = simfs.SimFS()
    s = store.Store(fs)
    model = {}
    for step in range(400):
        change = writes(rng)
        before = fs.bytes_written
        s.commit(change)
        model = apply(model, change)
        raw = sum(len(k.encode()) + len((v or "").encode()) for k, v in change.items())
        if fs.bytes_written - before > 4 * raw + 256 * len(change) + 256:
            fail(f"commit wrote {fs.bytes_written - before} bytes for {raw} bytes of input")
    size_check(fs, s, "after churn")
    for seed in range(60):
        fs = simfs.SimFS()
        steps = script(seed, 8) + [("compact", None)]
        total = total_operations(steps, fs, {})
        fs.crash_at = rng.randint(0, total)
        run(fs, steps, {})
        survivor = fs.crash(seed=seed, mode="keep")
        size_check(survivor, store.Store(survivor), f"seed {seed} after crash")
    fs = simfs.SimFS()
    s = store.Store(fs)
    for i in range(300):
        s.commit({f"key{i}": "x" * 100})
    for i in range(300):
        s.commit({f"key{i}": None})
    size_check(fs, s, "after deleting everything")


def check_performance():
    fs = simfs.SimFS()
    s = store.Store(fs)
    for i in range(20000):
        s.commit({f"k{i % 7000}": str(i)})
    s = store.Store(fs.crash(mode="lose"))
    if len(s.keys()) != 7000 or s.get("k0") != "14000":
        fail("wrong state after 20000 commits")


if __name__ == "__main__":
    group = sys.argv[1]
    limits = {"basics": 40, "transactions": 40, "crash": 60, "repeated": 60, "space": 40, "performance": 10}
    signal.signal(signal.SIGALRM, lambda *_: sys.exit("time budget exceeded"))
    signal.alarm(limits[group])
    {"basics": check_basics, "transactions": check_transactions, "crash": check_crash,
     "repeated": check_repeated, "space": check_space, "performance": check_performance}[group]()
