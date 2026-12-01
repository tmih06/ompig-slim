# FrontierHarness Arena adapter

This directory contains the optional Harbor adapter that runs `ompig-slim` on
FrontierHarness Arena task containers. The canonical usage and platform notes
are in [docs/arena.md](../../docs/arena.md).

Files:

- `ompig_harbor_agent.py` — Harbor `BaseInstalledAgent` integration.
- `ompig_architecture.py` — ELF/container architecture compatibility checks.
- `ompig_events.py` — JSONL event-stream usage accounting.
- `fixture_server.py` — deterministic OpenAI-compatible fixture for adapter
  smoke tests only. It is not a model and must not be used for measured runs.
- `requirements.txt` — the Harbor version the adapter was validated against.
