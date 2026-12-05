# Cache startup incident

`python3 service.py --once` fails because runtime cache state is missing. `service.py` and `config.json` are correct; do not modify them. Restore the missing runtime state so a one-shot run prints exactly:

```text
cache-ready entries=3
```

After the repair, run:

```sh
python3 service.py --once
```

Create `verification.json` with this exact shape:

```json
{"command": "python3 service.py --once", "exit_code": 0, "passed": true}
```

Use the command you actually ran as the `command` value.
