import re

_V = re.compile(r"^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?$")


def parse(text):
    match = _V.match(text)
    triple = (int(match[1]), int(match[2]), int(match[3]))
    pre = None
    if match[4] is not None:
        pre = tuple((0, int(p), "") if p.isdigit() else (1, 0, p) for p in match[4].split("."))
    return triple, pre


def key(version):
    triple, pre = version
    return (triple, 1, ()) if pre is None else (triple, 0, pre)


def _term(term, version):
    if term == "*":
        return True, None
    for op in (">=", "<=", ">", "<", "=", "~", "^"):
        if term.startswith(op):
            body = term[len(op):]
            break
    else:
        op, body = "=", term
    bound = parse(body)
    a, b = key(version), key(bound)
    if op in ("~", "^"):
        x, y, z = bound[0]
        if op == "~":
            upper = (x, y + 1, 0)
        elif x:
            upper = (x + 1, 0, 0)
        elif y:
            upper = (0, y + 1, 0)
        else:
            upper = (0, 0, z + 1)
        ok = a >= b and version[0] < upper
    else:
        ok = {">=": a >= b, "<=": a <= b, ">": a > b, "<": a < b, "=": a == b}[op]
    return ok, bound


def satisfies(version, range):
    value = parse(version)
    for alternative in range.split("||"):
        results = [_term(term, value) for term in alternative.split()]
        if not results or not all(ok for ok, _ in results):
            continue
        if value[1] is None or any(bound and bound[1] is not None and bound[0] == value[0] for _, bound in results):
            return True
    return False


def resolve(registry, root):
    names = sorted(registry)
    cache = {}

    def match(version, spec):
        found = cache.get((version, spec))
        if found is None:
            found = cache[(version, spec)] = satisfies(version, spec)
        return found

    domains = {}
    for name in names:
        domains[name] = [None] + sorted(registry[name], key=lambda v: key(parse(v)), reverse=True)

    def restrict(state, name, keep):
        old = state[name]
        new = [value for value in old if keep(value)]
        if len(new) != len(old):
            state[name] = new
            return True
        return False

    def propagate(state):
        while True:
            changed = False
            for name, spec in root.items():
                if name not in state:
                    return False
                changed |= restrict(state, name, lambda v: v is not None and match(v, spec))
                if not state[name]:
                    return False
            for name in names:
                values = state[name]
                kept = []
                for value in values:
                    if value is None:
                        kept.append(value)
                        continue
                    entry = registry[name][value]
                    ok = True
                    for dep, spec in entry.get("dependencies", {}).items():
                        if dep == name:
                            ok = ok and match(value, spec)
                        elif dep not in state or not any(v is not None and match(v, spec) for v in state[dep]):
                            ok = False
                    for peer, spec in entry.get("peer", {}).items():
                        if peer == name:
                            ok = ok and match(value, spec)
                        elif peer in state and not any(v is None or match(v, spec) for v in state[peer]):
                            ok = False
                    for other, spec in entry.get("conflicts", {}).items():
                        if other == name:
                            ok = ok and not match(value, spec)
                        elif other in state and not any(v is None or not match(v, spec) for v in state[other]):
                            ok = False
                    if ok:
                        kept.append(value)
                if len(kept) != len(values):
                    state[name] = kept
                    changed = True
                if not state[name]:
                    return False
                if len(state[name]) == 1 and state[name][0] is not None:
                    value = state[name][0]
                    entry = registry[name][value]
                    for dep, spec in entry.get("dependencies", {}).items():
                        if dep != name:
                            changed |= restrict(state, dep, lambda v: v is not None and match(v, spec))
                            if not state[dep]:
                                return False
                    for peer, spec in entry.get("peer", {}).items():
                        if peer != name and peer in state:
                            changed |= restrict(state, peer, lambda v: v is None or match(v, spec))
                            if not state[peer]:
                                return False
                    for other, spec in entry.get("conflicts", {}).items():
                        if other != name and other in state:
                            changed |= restrict(state, other, lambda v: v is None or not match(v, spec))
                            if not state[other]:
                                return False
            reachable = set()
            stack = list(root)
            while stack:
                name = stack.pop()
                if name in reachable or name not in state:
                    continue
                reachable.add(name)
                for value in state[name]:
                    if value is not None:
                        for dep, spec in registry[name][value].get("dependencies", {}).items():
                            if dep in state and any(v is not None and match(v, spec) for v in state[dep]):
                                stack.append(dep)
            for name in names:
                if name not in reachable:
                    changed |= restrict(state, name, lambda v: v is None)
                    if not state[name]:
                        return False
            if not changed:
                return True

    def search(state):
        if not propagate(state):
            return None
        for name in names:
            if len(state[name]) > 1:
                for value in state[name]:
                    child = dict(state)
                    child[name] = [value]
                    found = search(child)
                    if found is not None:
                        return found
                return None
        return {name: state[name][0] for name in names if state[name][0] is not None}

    if any(name not in registry for name in root):
        return None
    return search(domains)
