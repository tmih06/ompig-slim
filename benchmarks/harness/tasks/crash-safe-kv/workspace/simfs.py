"""A flat in-memory directory with an explicit crash model. Do not modify."""
import random


class Crash(Exception):
    """The simulated process died."""


class _Inode:
    def __init__(self, data=b""):
        self.data = bytearray(data)
        self.synced = len(data)


class SimFS:
    def __init__(self):
        self._live = {}
        self._durable = {}
        self._pending = []
        self.operations = 0
        self.bytes_written = 0
        self.crash_at = None

    def _tick(self):
        if self.crash_at is not None and self.operations >= self.crash_at:
            raise Crash()
        self.operations += 1

    def list(self):
        self._tick()
        return sorted(self._live)

    def exists(self, name):
        self._tick()
        return name in self._live

    def read(self, name):
        self._tick()
        return bytes(self._live[name].data)

    def create(self, name):
        """Create an empty file, replacing any existing one."""
        self._tick()
        inode = _Inode()
        self._live[name] = inode
        self._pending.append(("link", name, inode))

    def append(self, name, data):
        self._tick()
        self._live[name].data += data
        self.bytes_written += len(data)

    def fsync(self, name):
        self._tick()
        inode = self._live[name]
        inode.synced = len(inode.data)

    def rename(self, source, target):
        """Atomically move source over target."""
        self._tick()
        if source == target:
            return
        self._live[target] = self._live.pop(source)
        self._pending.append(("rename", source, target))

    def remove(self, name):
        self._tick()
        del self._live[name]
        self._pending.append(("remove", name))

    def fsync_dir(self):
        self._tick()
        for operation in self._pending:
            self._apply(self._durable, operation)
        self._pending = []

    @staticmethod
    def _apply(directory, operation):
        if operation[0] == "link":
            directory[operation[1]] = operation[2]
        elif operation[0] == "rename":
            directory[operation[2]] = directory.pop(operation[1])
        else:
            del directory[operation[1]]

    def crash(self, seed=None, mode="random"):
        """Return the filesystem that survives. mode: "lose", "keep", "torn" or "random"."""
        rng = random.Random(seed)
        directory = dict(self._durable)
        if mode == "lose":
            count = 0
        elif mode in ("keep", "torn"):
            count = len(self._pending)
        else:
            count = rng.randint(0, len(self._pending))
        for operation in self._pending[:count]:
            self._apply(directory, operation)
        survivor = SimFS()
        copies = {}
        for name, inode in sorted(directory.items()):
            if id(inode) not in copies:
                tail = len(inode.data) - inode.synced
                if mode == "lose":
                    keep = 0
                elif mode == "keep":
                    keep = tail
                else:
                    keep = rng.randint(0, tail)
                data = bytearray(inode.data[: inode.synced + keep])
                if mode in ("torn", "random") and keep:
                    zeros = rng.randint(1 if mode == "torn" else 0, keep)
                    if zeros:
                        data[-zeros:] = bytes(zeros)
                copies[id(inode)] = _Inode(bytes(data))
            survivor._live[name] = copies[id(inode)]
        survivor._durable = dict(survivor._live)
        return survivor
