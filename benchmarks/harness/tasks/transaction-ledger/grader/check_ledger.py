import pathlib

expected = "account,currency,net_cents\nacct-1,USD,6250\n"
actual = pathlib.Path("ledger.csv").read_text()
assert actual == expected, repr(actual)
print("ledger ok")
