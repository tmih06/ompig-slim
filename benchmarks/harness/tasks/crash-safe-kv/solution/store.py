import json
import struct
import zlib

LOG = "log"
TEMP = "log.tmp"


class Conflict(Exception):
    pass


def _record(writes):
    body = json.dumps(writes, ensure_ascii=False, separators=(",", ":")).encode()
    return struct.pack(">II", len(body), zlib.crc32(body)) + body


class Store:
    def __init__(self, fs):
        self.fs = fs
        self.data = {}
        self.version = 0
        self.modified = {}
        self.history = {}
        self.open_snapshots = 0
        if fs.exists(LOG):
            raw = fs.read(LOG)
            offset = 0
            while offset + 8 <= len(raw):
                size, check = struct.unpack_from(">II", raw, offset)
                body = raw[offset + 8:offset + 8 + size]
                if size == 0 or len(body) != size or zlib.crc32(body) != check:
                    break
                self._apply(json.loads(body.decode()))
                offset += 8 + size
        self.history = {}
        self.modified = {}
        # Rewriting makes the observed state durable and drops any torn tail.
        self.compact()

    def _apply(self, writes):
        self.version += 1
        for key, value in writes.items():
            self.history.setdefault(key, [(0, self.data.get(key))]).append((self.version, value))
            self.modified[key] = self.version
            if value is None:
                self.data.pop(key, None)
            else:
                self.data[key] = value

    def get(self, key):
        return self.data.get(key)

    def keys(self):
        return sorted(self.data)

    def commit(self, writes):
        if not writes:
            return
        self.fs.append(LOG, _record(writes))
        self.fs.fsync(LOG)
        self._apply(dict(writes))

    def compact(self):
        self.fs.create(TEMP)
        items = list(self.data.items())
        for start in range(0, len(items), 64):
            self.fs.append(TEMP, _record(dict(items[start:start + 64])))
        self.fs.fsync(TEMP)
        self.fs.rename(TEMP, LOG)
        self.fs.fsync_dir()

    def begin(self):
        return _Transaction(self)

    def value_at(self, key, version):
        if self.modified.get(key, 0) <= version:
            return self.data.get(key)
        for stamp, value in reversed(self.history[key]):
            if stamp <= version:
                return value
        return None


class _Transaction:
    def __init__(self, store):
        self.store = store
        self.start = store.version
        self.reads = set()
        self.writes = {}
        self.done = False

    def _live(self):
        if self.done:
            raise RuntimeError("transaction is finished")

    def get(self, key):
        self._live()
        if key in self.writes:
            return self.writes[key]
        self.reads.add(key)
        return self.store.value_at(key, self.start)

    def put(self, key, value):
        self._live()
        self.writes[key] = value

    def delete(self, key):
        self._live()
        self.writes[key] = None

    def commit(self):
        self._live()
        self.done = True
        if not self.writes:
            return
        if any(self.store.modified.get(key, 0) > self.start for key in self.reads | set(self.writes)):
            raise Conflict()
        self.store.commit(self.writes)

    def abort(self):
        self._live()
        self.done = True
