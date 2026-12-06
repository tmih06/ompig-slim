# Crash-safe transactional key-value store

Implement `Store` and `Conflict` in `store.py` on top of the filesystem in
`simfs.py`. The store may touch durable state only through that object, and
`Store` keeps no state outside the instance.

## API

    store = Store(fs)          # open; recovers whatever a crash left behind
    store.get(key)             # str value, or None
    store.keys()               # sorted list of live keys
    store.commit(writes)       # dict key -> str, or None to delete
    txn = store.begin()
    txn.get(key)
    txn.put(key, value)
    txn.delete(key)
    txn.commit()
    txn.abort()
    store.compact()

Keys and values are arbitrary Python `str` objects without lone surrogates,
including empty strings, newlines, NUL characters and non-BMP text.

**Transactions** read a snapshot: `txn.get` returns the value as of `begin()`,
overlaid with the transaction's own writes, no matter what commits later.
`txn.commit()` raises `Conflict` (and applies nothing) if any key the
transaction read from the snapshot or wrote has been committed to since its
`begin()`. Reading a key the transaction had already written does not add it to
the read set. `store.commit` counts as a commit; writing the value a key already
has, or deleting a missing key, still counts. A transaction that wrote nothing
always commits. After `commit` or `abort` (also after a `Conflict`), any further
use of the transaction raises `RuntimeError`. Compaction is not a commit.

## Filesystem

`simfs.SimFS` is a single flat directory. Read `simfs.py`; its crash model is:

* File **content** becomes durable only through `fsync(name)`. At a crash, of the
  bytes appended to a file since its last `fsync`, any prefix may survive, and
  any number of trailing bytes of that surviving prefix may read as zeros.
* **Directory operations** (`create`, `rename`, `remove`) become durable only
  through `fsync_dir()`. At a crash, any prefix of the operations since the last
  `fsync_dir` survives, in order. `fsync(name)` does not persist the directory
  entry.
* A crash can happen before any filesystem call, including during `Store(fs)`
  and `compact()`. The process then disappears; a new `Store` is opened on what
  survived.

## Durability requirements

1. When `commit` returns, its writes survive any later crash.
2. A commit is atomic: after a crash either all of its writes are visible or none.
3. A commit interrupted by a crash may or may not be visible; every earlier
   completed commit must be.
4. Once any `Store` instance has *observed* a state (a successful open), a later
   crash must never take the store back to an older state, and an interrupted
   commit that was not visible at one open must never reappear.
5. All of the above hold across any number of successive crashes, with commits
   made between them.
6. Compaction never changes visible state, whatever interrupts it.

## Space

After `compact()` returns, the total size of all files must be at most
`2 * L + 4096` bytes, where `L` is the sum of the UTF-8 lengths of live keys and
values plus 32 bytes per live key, and there must be at most 3 files. The same
bound must hold after opening a store on a crashed filesystem and then calling
`compact()`.

## Performance

`commit` must cost I/O proportional to the size of the commit, not of the store:
bytes written by one `commit` call are at most `4 * (UTF-8 size of its keys and
values) + 256 * (number of keys)+ 256`. 20,000 single-key commits followed by a
reopen must take under 10 seconds.
