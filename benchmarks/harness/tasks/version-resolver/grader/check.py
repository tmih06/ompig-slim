import itertools
import os
import random
import signal
import sys

sys.path.insert(0, os.getcwd())
import oracle_ref as ref
import resolver

VERSIONS = ["0.0.1", "0.0.2", "0.1.0", "0.2.0", "0.2.5", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta",
            "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.2.0", "1.2.3-pre.1", "1.2.3", "1.3.0",
            "2.0.0-alpha", "2.0.0", "10.0.0"]


def brute(registry, root):
    names = sorted(registry)
    domains = [[None] + sorted(registry[n], key=lambda v: ref.key(ref.parse(v)), reverse=True) for n in names]
    if any(n not in registry for n in root):
        return None
    for combo in itertools.product(*domains):
        chosen = {n: v for n, v in zip(names, combo) if v is not None}
        if valid(registry, root, chosen):
            return chosen
    return None


def valid(registry, root, chosen):
    for n, spec in root.items():
        if n not in chosen or not ref.satisfies(chosen[n], spec):
            return False
    for n, v in chosen.items():
        entry = registry[n][v]
        for dep, spec in entry.get("dependencies", {}).items():
            if dep not in chosen or not ref.satisfies(chosen[dep], spec):
                return False
        for peer, spec in entry.get("peer", {}).items():
            if peer in chosen and not ref.satisfies(chosen[peer], spec):
                return False
        for other, spec in entry.get("conflicts", {}).items():
            if other in chosen and ref.satisfies(chosen[other], spec):
                return False
    seen, stack = set(), list(root)
    while stack:
        n = stack.pop()
        if n not in seen:
            seen.add(n)
            stack.extend(registry[n][chosen[n]].get("dependencies", {}))
    return seen == set(chosen)


def random_term(rng, pool):
    v = rng.choice(pool)
    return rng.choice(["", "=", ">", ">=", "<", "<=", "~", "^", "^", ">="]) + v


def random_range(rng, pool):
    alternatives = []
    for _ in range(rng.choice([1, 1, 1, 2])):
        terms = ["*"] if rng.random() < 0.2 else [random_term(rng, pool) for _ in range(rng.choice([1, 1, 2]))]
        alternatives.append(" ".join(terms))
    return " || ".join(alternatives)


def check_ranges():
    rng = random.Random(11)
    for version in VERSIONS:
        for term in VERSIONS:
            for op in ["", "=", ">", ">=", "<", "<=", "~", "^"]:
                expect(resolver.satisfies(version, op + term), ref.satisfies(version, op + term), (version, op + term))
    for _ in range(4000):
        version, spec = rng.choice(VERSIONS), random_range(rng, VERSIONS)
        expect(resolver.satisfies(version, spec), ref.satisfies(version, spec), (version, spec))


def random_instance(rng, features):
    names = rng.sample(["a", "b", "c", "d", "e", "f"], rng.randint(3, 5))
    pool = ["0.1.0", "0.2.0", "1.0.0-rc.1", "1.0.0", "1.1.0", "2.0.0"]
    registry = {}
    for n in names:
        registry[n] = {}
        for v in rng.sample(pool, rng.randint(1, 4)):
            entry = {}
            for field, chance in features:
                for other in names:
                    if rng.random() < chance:
                        spec = rng.choice(["*", "^1.0.0", ">=0.2.0", "<2.0.0", "^0.1.0", ">=1.0.0-rc.1", "1.0.0", "~1.1.0 || 2.0.0", ">0.1.0 <=1.1.0"])
                        entry.setdefault(field, {})[other] = spec
            registry[n][v] = entry
    root = {n: rng.choice(["*", "*", ">=0.1.0", "^1.0.0", ">=1.0.0-rc.1"]) for n in rng.sample(names, rng.randint(1, 2))}
    return registry, root


def differential(seed, count, features):
    rng = random.Random(seed)
    for _ in range(count):
        registry, root = random_instance(rng, features)
        expect(resolver.resolve(registry, root), brute(registry, root), (registry, root))


def check_dependencies():
    differential(21, 500, [("dependencies", 0.22)])


def check_peers_and_conflicts():
    differential(31, 600, [("dependencies", 0.25), ("peer", 0.1), ("conflicts", 0.08)])


def check_scale():
    versions = [f"1.{i}.0" for i in range(12)]
    registry = {f"a{i:02d}": {v: {} for v in versions} for i in range(30)}
    registry["zz"] = {v: {"dependencies": {f"a{i:02d}": "<1.3.0" for i in range(30)}} for v in versions}
    root = {n: "*" for n in registry}
    expected = {f"a{i:02d}": "1.2.0" for i in range(30)}
    expected["zz"] = "1.11.0"
    expect(resolver.resolve(registry, root), expected, "late constraint")
    registry["zz"] = {v: {"dependencies": {"a07": ">=2.0.0"}} for v in versions}
    expect(resolver.resolve(registry, root), None, "late contradiction")
    chain = {f"p{i:02d}": {v: ({"dependencies": {f"p{i + 1:02d}": f"<={v}"}} if i < 59 else {}) for v in versions} for i in range(60)}
    # p(i+1) <= p(i) and p59 pinned to 1.4.0: every earlier package may still be 1.11.0.
    highest = {f"p{i:02d}": "1.11.0" for i in range(59)}
    highest["p59"] = "1.4.0"
    expect(resolver.resolve(chain, {"p00": "*", "p59": "1.4.0"}), highest, "chain")


def expect(actual, wanted, context):
    if actual != wanted:
        raise SystemExit(f"mismatch for {context!r}: got {actual!r}, expected {wanted!r}"[:2000])


if __name__ == "__main__":
    limits = {"ranges": 30, "dependencies": 40, "peers-conflicts": 40, "scale": 5}
    group = sys.argv[1]
    signal.signal(signal.SIGALRM, lambda *_: sys.exit("time budget exceeded"))
    signal.alarm(limits[group])
    {"ranges": check_ranges, "dependencies": check_dependencies,
     "peers-conflicts": check_peers_and_conflicts, "scale": check_scale}[group]()
