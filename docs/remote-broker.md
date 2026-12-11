# Remote ompig-slim broker

The broker owns a **canonical SQLite credential vault and OAuth refresher**, like
oh-my-pi's auth broker. Clients receive access credentials, never real refresh
tokens, and still call providers directly. This is not an inference gateway:
prompts, responses, tools, session contents and workspaces do not pass through it.
Account routing sends session and model IDs to coordinate sticky account assignments.
Portable preferences synchronize separately with revision checks.

## Deploy

```sh
make build-broker
export OMPIG_BROKER_TOKEN="$(openssl rand -hex 32)" # save securely
./bin/ompig-slim-broker --data-dir=./broker-data
```

Default bind: `127.0.0.1:8765`. Use an HTTPS reverse proxy, private encrypted
network or SSH tunnel for remote access. TLS is operator-owned. One server process
owns the data directory; a filesystem lock refuses a second owner.

On Unix, the directory is mode 0700 and `agent.db` is mode 0600. On Windows,
the directory and stored files are restricted to the current user with DACLs.
The directory also contains SQLite WAL/SHM files, portable preference files,
`themes/` once a theme has been written, and `server.lock`. Keep the volume across upgrades.
Use SQLite-aware backups or stop the service before copying the database.

### Back up or switch to standalone mode

Both modes use the **same `agent.db` file and schema**, not a broker-specific
credential database. Copying it preserves real access/refresh tokens, account
identities, selection, logout tombstones and quota blocks. No JSON export/import
or credential migration command is needed for a whole-database transfer.

1. Stop the broker gracefully and close every other process using that database.
   Do not leave another machine rotating the same accounts during the transfer.
2. Back up the destination profile, then copy `<broker-data-dir>/agent.db` to
   `<standalone-agent-dir>/agent.db` with mode 0600. Never overwrite an open
   destination database or leave its old `agent.db-wal`/`agent.db-shm` alongside
   the replacement; move the entire old database set into the backup first.
3. Clear the destination's saved broker connection with `ompig-slim broker clear`
   and unset `OMPIG_BROKER_URL`, `OMPIG_BROKER_TOKEN`, and
   `OMPIG_BROKER_TOKEN_FILE`. Start standalone mode on that agent directory.

To switch back, stop standalone mode and copy its closed `agent.db` into the
broker data directory instead. Starting the broker opens that exact database;
configure client connections again as needed. Transfer ownership rather than
running both copies: each copy contains the same potentially single-use OAuth
refresh tokens.

A clean last SQLite close checkpoints its WAL, making the main file transferable
on its own. For a live backup, use SQLite's backup API (for example
`sqlite3 /path/to/agent.db ".backup '/safe/backup/agent.db'"`). **Do not copy only
`agent.db` while it is open or after an unclean shutdown**: recent writes may
still be in `agent.db-wal`. Recover/close it first, use a SQLite-aware backup, or
preserve the stopped database and WAL together. Live backups are suitable for
recovery, not concurrent use of cloned OAuth credentials.

The database does not include preference documents or the broker's bearer token.
Copy the allowlisted settings/model/keybinding files separately for a full
portable profile, and configure the new broker's bearer separately if applicable.
Keep all backups private: unlike HTTP snapshots, the database contains real
refresh tokens. See `TestAgentDBTransfersBetweenBrokerAndStandalone` for the
round-trip portability regression test.

### Container

Releases publish `linux/amd64` and `linux/arm64` images:

```sh
docker volume create ompig-profile
export OMPIG_BROKER_TOKEN="$(openssl rand -hex 32)"
docker run -d --name ompig-broker \
  -p 127.0.0.1:8765:8765 -e OMPIG_BROKER_TOKEN \
  -v ompig-profile:/data \
  ghcr.io/tmih06/ompig-slim-broker:<version>
```

Build locally with `make build-broker-image`. The image runs as UID/GID 10001;
bind mounts must be writable by that UID. `/data` permissions are tightened at
startup. `/healthz` is public and backs the Docker health check. `--version`
reports the release tag. A missing bearer stops startup before creating files.

The broker needs outbound access to the OAuth providers it refreshes, including
any provider-specific host/environment configuration those flows require. It does
not need model catalogs, an inference runtime or an OAuth callback listener.
Custom OAuth refresh implementations must be registered on the broker too;
client-only extension code cannot execute on the server.

## Connect clients

Open `/login`, choose **Remote ompig-slim broker**, and enter the URL and shared
secret. Verification must succeed before saving. Restart to activate the new
connection; changing discovery while a runtime is running is not supported.

To disconnect from the TUI when a device-local saved connection exists, open
`/logout` and select **Remote ompig-slim broker** (`[profile sync]`). This
removes `<agent-dir>/remote-broker.json` and its secret without touching
hosted broker state, synchronized preferences, or pre-existing local
credentials, and requires a restart before local credential-store discovery
takes effect. Connections supplied solely through environment variables are not
offered as removable in `/logout`; if `OMPIG_BROKER_*` overrides remain set,
unset them and restart to disconnect completely.

The device-local `<agent-dir>/remote-broker.json` is mode 0600 and never uploaded
or stored as a provider credential. Failed verification leaves an existing
connection untouched. Existing provider endpoints and model selections remain
unchanged.

For unattended provisioning:

```sh
ompig-slim broker setup --url https://broker.example.com \
  --token-file /run/secrets/broker --verify
ompig-slim broker show   # URL and secret presence, never the secret
ompig-slim broker clear  # disconnect on next startup; preferences remain
```

The secret resolves from `--token-file`, `--token`, `OMPIG_BROKER_TOKEN_FILE`,
`OMPIG_BROKER_TOKEN`, then stdin (`--token-stdin`). Prefer a mounted file or pipe
instead of exposing it in argv. `--verify` is optional for provisioning before
the server exists. A different saved destination requires `--force`; identical
setup is a no-op.

Alternatively set `OMPIG_BROKER_URL` and `OMPIG_BROKER_TOKEN` (or
`OMPIG_BROKER_TOKEN_FILE`). An explicit environment URL requires an environment
secret and never borrows one from the saved connection. A secret-only override
rotates the saved URL's secret. An unreadable secret file is an error. URLs must
be HTTP(S) origins without credentials, paths, query strings or fragments.

## Credentials and migration

A configured broker **replaces** the profile's local credential store. Client
reads fetch redacted snapshots with a shared, one-second in-memory view; they
create no local credential database or disk snapshot cache. Successful local
mutations invalidate that view immediately; another client's credential changes
become visible on the next fetch after expiry. Failed fetches never serve an
expired view. Non-secret account lists share the same one-second in-memory
horizon so sequential startup and availability phases do not each pay another
network round trip; local mutations invalidate that metadata immediately, while
presence/count aggregate endpoints and quota reads remain live. Read-only quota
checks do not discard unchanged credentials. Account selection, logout and quota
blocks persist on the broker and are visible to every client. Session assignments
and allocation state also persist there and coordinate all clients. Clients
include narrow plan and quota-window observations in assignment requests. Usage
fetches remain on the client, while the host chooses and reserves the account
inside its SQLite transaction. See
[account routing](account-routing.md) for eligibility, stickiness, and reset behavior.
Upgrade clients and the broker together for session-assignment support. Login still runs
the browser/device flow on the client, then uploads the result to the broker
before returning. Subsequent refreshes run only on the broker.

Local credentials are not uploaded implicitly. Transfer them explicitly:

```sh
ompig-slim broker migrate --from-local
```

This imports enabled local stored accounts, including their real refresh tokens.
Existing broker identities, including logout tombstones, are skipped: repeating
migration cannot roll back a rotation or revive logout. Local credentials remain
untouched for recovery, and broker-configured runtimes never read them for
authentication. Machine-local credential artifacts are the one ownership
exception: broker snapshot reconciliation uses the union of broker rows and
those surviving local recovery rows, so migration cannot make another client's
snapshot delete an ACP profile the recovery row still owns. If the recovery
vault cannot be read, artifact deletion is skipped rather than acting on a
partial ownership view. Stop old local-only clients before transferring
ownership; they could otherwise spend an old refresh token. Remove obsolete
local secrets/backups when recovery is no longer needed. Environment-only keys
are not migrated.

The broker has one current credential protocol: SQLite-backed vault APIs and
redacted snapshots. Local accounts are transferred explicitly with
`broker migrate --from-local`; there is no hosted credential-document format or
client-side credential sync protocol. Upgrade the broker and clients together.

## OAuth and failure semantics

The broker sweeps immediately and every minute, targeting OAuth credentials
expiring within five minutes. Sweeps do not overlap. Manual refresh and background
refresh share the existing SQLite per-account refresh leases and fenced writes.
Concurrent requests observing the same access token reuse the first rotation.
A refresh never resurrects an account logged out during exchange.

Antigravity grants use Antigravity's published desktop OAuth client, not the
Gemini CLI client. The broker must include this provider-specific client for
imported Antigravity accounts to refresh; updating only the quota-fetching client
cannot fix a broker returning `unauthorized_client`. Accounts originally signed
in using the wrong desktop client may need signing in again after upgrading.
A Codex `refresh_token_invalidated` rejection requires signing in to that exact
account again; retrying quota or token refresh cannot restore an invalidated grant.

Once an exchange starts, the broker finishes and persists it despite client
cancellation or a disconnected response. Retrying with the old observed access
token returns the committed rotation instead of spending the refresh token again.
Shutdown drains HTTP handlers and waits for the background sweep before closing
SQLite. A process crash between provider rotation and SQLite commit can still
require signing in again; no transaction spans the external OAuth provider.

Quota probes still contact providers from the client. If a broker-owned OAuth
access token returns HTTP 401 before its recorded expiry, the client resolves
that exact account through the broker and retries once only if the bearer
changes. This recovers Antigravity usage and Codex plan metadata without exposing
refresh tokens or changing account selection. HTTP 403 and transient provider
failures do not trigger this recovery; a quota failure alone never logs out an
account. Antigravity authentication errors are surfaced rather than reported as
an empty quota response. This recovery is client-side and uses the existing
broker refresh API; it does not require a new broker endpoint.

Transient failures retain credentials for retry. Existing provider-specific
permanent-failure handling remains in force (notably Codex JSON retirement);
unclassified errors are not guessed to mean logout. One failing account does not
prevent other accounts refreshing. HTTP errors never echo provider error bodies
or credential material.

A down/refusing broker leaves the CLI repair/version commands usable and reports
`profile sync pending (will retry): …`. Preference reconciliation keeps retrying
without a restart. Invalid bootstrap configuration reports `profile sync inactive: …`
and requires repair and restart. Neither case **falls back to local credentials**.
Credential access fails until connectivity/configuration is repaired. Runtime or
environment API-key overrides retain their existing explicit semantics; these are
not a fallback to stored local secrets.

## Preference synchronization

| State | Behavior |
| --- | --- |
| `settings.json`, `keybindings.json` | Bidirectional document sync |
| `models.json`, `models.yml`, `models.yaml` | Copied unchanged, including embedded keys and custom endpoints |
| Stored accounts, selection, quota blocks | Owned by broker SQLite, accessed via vault APIs |
| Refresh leases | Internal broker SQLite coordination, never client-owned |
| Session contents, project `.pi`, tools, workspaces, logs | Local, never uploaded |
| Session assignments and routing cursors | Owned by broker SQLite; clients send session and model IDs, not session contents |
| Profile `themes/*.json` | Bidirectional per-file sync, including deletion |
| Skills, extensions, MCP state, other files | Not synchronized |

Preferences reconcile at startup, every five seconds and on normal exit. The
five fixed preference documents and discovered profile `themes/*.json` files
reconcile concurrently under one cross-process profile lock, with per-document
CAS and ancestry unchanged. Theme discovery uses a hosted name listing and a
private per-host client index that retains previously seen names so deletions
remain retryable after restart. Only direct JSON children are shared; nested,
project, package and externally referenced themes remain local. Symlink theme
files/directories are refused. Theme ancestry and first-adoption backups use
hashed names to keep them flat and within filesystem filename limits. Only a
write creates the `themes` directory: discovery, reads and an empty sync leave the
profile without one, so a broker that stored no theme keeps a data directory
holding only synchronized documents. Each poll
waits for every document and reports failures in file order. This overlaps network latency
without increasing polling frequency. Theme discovery adds one listing request
per poll; upgrade clients and the broker together. A name absent from both the
profile and the host is pruned from the index and its ancestry with it, so the
per-poll cost tracks the themes that exist rather than every name ever seen. See
[remote latency measurements](benchmarks.md#remote-client-round-trip-latency)
for the delayed-network comparison and reproduction command. First
connection adopts hosted files and privately backs up differing local files as
`.broker-sync-<host-hash>-<filename>.backup`; absent hosted files are seeded from
local copies. Later edits and deletion tombstones use per-document CAS.
Conflicting edits preserve both copies and open a dialog in interactive mode.
Choose **Keep local** or **Use hosted** for each file; the selected version is
then committed with CAS. Non-interactive and dismissed dialogs leave the
conflict unresolved and retry later. A failed document does not stop unrelated
documents from synchronizing. Do not delete ancestry files to suppress conflicts.
Startup failures keep the five-second retry loop and normal-exit flush active;
a failed active-session preference flush can fail CLI exit. Until initial sync
succeeds, an unavailable broker does not fail otherwise usable CLI repair commands.

A poll that replaces a local document reaches the running session, so an edit
made on one machine applies on the others without a restart. The session re-reads
its settings and keybindings on the owner loop, using the same steps `/reload`
uses for them and none of its resource, extension or catalog rebuild. Only a poll
that actually rewrote a file signals: an idle tick and this client's own upload
stay silent, so settings are not re-applied every five seconds.

The active model is left alone. A pull can repoint a role while a turn streams,
and switching mid-run would replay a request after streamed output; the received
assignment resolves on the next selection. Settings that only affect newly created
state (prompt templates, skills, extension packages) still need `/reload` or a new
session, and a catalog change still needs `F5` in the manager. Client
paths/environment references are not rewritten, so referenced resources must
exist on each client.
Shared settings may run commands or load packages: trust the broker as fully as
your profile. Disconnecting (via `/logout` or `ompig-slim broker clear`) does
not export hosted credentials back to local SQLite; only pre-existing local
credentials remain after disconnecting.

## API and security boundary

Every data route requires `Authorization: Bearer …`; only `GET /healthz` is public.
The server hashes the configured bearer in memory and compares in constant time.
Bearer authentication is not stored in SQLite. Rotate `OMPIG_BROKER_TOKEN` and
restart, then update clients.

| Route | Contract |
| --- | --- |
| `GET /v1/snapshot` | Live enabled accounts with access credentials; OAuth refresh replaced by `__OMPIG_REMOTE_REFRESH__` |
| `POST /v1/credential` | `operation`: `save`, `modify`, `import`, `select`, `delete-account`, `delete`, `blocked`, `block`, `clear-blocks`, `session-account`, `set-session-account`. `delete-account` accepts a null/omitted `accountKey` to remove only the identity-less row; `select` requires a string key. |
| `POST /v1/credential/refresh` | Exact provider/account and observed credential; host refreshes and returns redacted result |
| `GET /v1/themes` | Direct profile theme names, used for discovery |
| `GET/PUT /v1/items/{name}` | Allowlisted preferences or `themes/<filename>.json`; writes require `If-Match` |

Vault requests use `provider`, nullable `accountKey`, and operation-specific
`credential`, `expected`, `scope`, `scopes`, or `untilMs`. Generic `modify` uses
CAS against `expected`; conflicts return 412 without replaying callbacks.
`explicit` distinguishes an exact nil identity from the provider's selection.
Quota blocks use longest-deadline-wins. `import` only inserts missing identities.
`session-account` accepts `route` with nonempty `sessionId` and `modelId` for
any provider. With `reserve: true`, it atomically reserves an assignment. With
`reserve: false`, it previews without writing. It returns an account selection
with `accountKey` and `accountKeySet`, or null when every candidate is unavailable.
`set-session-account` persists an exact fallback using `route` and nullable
`accountKey`. Neither operation returns credentials or changes global selection.
The broker exposes no credential-document or client lease routes.

Trusted direct clients can read access tokens and API keys, not refresh tokens.
This is not a secret-isolating inference gateway or a multi-tenant authorization
system. The bearer still grants broad account mutation authority. Both the vault
and synchronized embedded keys are plaintext at rest: use private permissions,
encrypted volumes and transport encryption. Application-level/end-to-end
encryption and per-device grants are not implemented. Client requests are bounded
to 20 seconds, refuse redirects and cap response reads; vault uploads are capped
at 8 MiB. SIGINT/SIGTERM allows 30 seconds to drain HTTP work.
