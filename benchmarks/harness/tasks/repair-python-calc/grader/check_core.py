import pathlib
import sys

sys.path.insert(0, str(pathlib.Path.cwd()))
import calc

assert calc.add(2, 3) == 5
assert calc.add(-4, 9) == 5
assert calc.add(0, 0) == 0
assert calc.divide(7, 2) == 3.5
assert calc.divide(-8, 2) == -4.0
try:
    calc.divide(1, 0)
except ValueError:
    pass
else:
    raise AssertionError("divide by zero must raise ValueError")
print("calculator behavior ok")
