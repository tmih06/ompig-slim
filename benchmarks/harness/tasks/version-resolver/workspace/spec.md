# Dependency resolver

Implement two functions in `resolver.py`.

    satisfies(version: str, range: str) -> bool
    resolve(registry: dict, root: dict) -> dict | None

## Versions

A version is `MAJOR.MINOR.PATCH` or `MAJOR.MINOR.PATCH-PRERELEASE`. Numbers
are non-negative integers without leading zeros. PRERELEASE is dot-separated
identifiers made of ASCII letters, digits and `-`. Precedence follows SemVer 2.0:
compare MAJOR, MINOR, PATCH numerically. A version with a prerelease is lower
than the same triple without one. Prerelease identifiers compare left to right:
all-digit identifiers compare numerically and are lower than other identifiers;
other identifiers compare by ASCII order; if all shared identifiers are equal,
the shorter list is lower.

## Ranges

A range is one or more alternatives separated by `||`. A version satisfies a
range if it satisfies any alternative. An alternative is one or more
space-separated terms, all of which must hold:

| Term | Meaning |
|---|---|
| `*` | any version |
| `V` or `=V` | equal to V |
| `>V`, `>=V`, `<V`, `<=V` | ordered comparison |
| `~X.Y.Z[-P]` | `>=X.Y.Z[-P]` and below `X.(Y+1).0` |
| `^X.Y.Z[-P]` | `>=X.Y.Z[-P]` and below the next version that changes the left-most non-zero of X, Y, Z (`^1.2.3` is below `2.0.0`, `^0.2.3` below `0.3.0`, `^0.0.3` below `0.0.4`, `^0.0.0` below `0.0.1`) |

The upper bound of `~` and `^` also excludes every prerelease of the bound
(`^1.2.3` never admits `2.0.0-alpha`).

**Prerelease gate.** A version that has a prerelease satisfies an alternative
only if all terms hold AND at least one term in that same alternative was
written with a version that has a prerelease and the same MAJOR.MINOR.PATCH.
The bounds implied by `~` and `^` never open the gate by themselves, and `*`
never admits a prerelease.

## Registry

    registry = {name: {version: {"dependencies": {name: range},
                                 "peer": {name: range},
                                 "conflicts": {name: range}}}}
    root = {name: range}

Each of the three inner keys is optional. A range may name a package that is not
in the registry or that has no matching version.

## Valid solutions

A solution maps some package names to one version each (never two versions of a
name). It is valid when:

1. every package in `root` is installed at a satisfying version;
2. for every installed package, each of its `dependencies` is installed at a
   satisfying version;
3. for every installed package, each `peer` entry whose package is installed is
   satisfied. A peer entry never causes installation;
4. for every installed package, no `conflicts` entry matches an installed
   version (a package that is not installed never conflicts);
5. every installed package is reachable from `root` by following
   `dependencies` of installed versions. Mutual dependencies that nothing
   reachable asks for are therefore not allowed.

## Which solution to return

`resolve` returns `None` if no valid solution exists. Otherwise it returns the
single best one. To compare two solutions, walk every package name in the
registry in ascending string order and look at the first name where they differ:
a solution that does **not** install that name beats one that does; if both
install it, the higher version wins.

## Performance

`resolve` must finish within 5 seconds for registries of up to 60 packages with
up to 12 versions each, including unsatisfiable ones whose contradiction is
visible from a package's direct requirements.
