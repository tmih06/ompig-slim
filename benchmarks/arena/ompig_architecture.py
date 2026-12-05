"""Executable architecture helpers for the Harbor ompig-slim adapter."""
from pathlib import Path


def elf_machine(path: Path) -> str | None:
    with path.open("rb") as handle:
        header = handle.read(20)
    if len(header) < 20 or header[:4] != b"\x7fELF":
        return None
    byteorder = "little" if header[5] == 1 else "big"
    machine = int.from_bytes(header[18:20], byteorder)
    return {
        40: "arm",
        62: "x86_64",
        183: "aarch64",
        243: "riscv64",
    }.get(machine, f"elf-machine-{machine}")


def normalized_machine(value: str) -> str:
    machine = value.strip().lower()
    return {
        "amd64": "x86_64",
        "x64": "x86_64",
        "arm64": "aarch64",
    }.get(machine, machine)
