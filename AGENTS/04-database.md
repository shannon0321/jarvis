# Database and stored state

## Two owners, two files

| Set | Database file | Migrations | Owner |
| --- | --- | --- | --- |
| Hub | `hub.sqlite` | `server/internal/db/migrations/hub/` | Routing, authentication, device credentials and Hub settings |
| Manager | `manager.sqlite` | `server/internal/db/migrations/manager/` | Assistant state, devices and extensions |

The default database directory is `$PERSONA_HOME/db` (normally `~/.persona/db`). Set
`PERSONA_DATABASE_DIR` to an absolute path to override it. A table belongs to the side that reads and writes
it. `TestStoresTouchTheirOwnTables` checks the ownership boundary. Cross-process requests go over the bus.

The private knowledge checkout has a rebuildable SQLite projection in its own state directory.
The SQL in `internal/db/knowledgeindex` owns that file. It contains no Hub or Manager state
and needs no application migration.

## Migrations

Each set begins at `0001_baseline.sql`. Name later migrations by their UTC creation second and keep them in
exactly one set.

```bash
cd server/internal/db/migrations/manager
touch "$(date -u +%Y%m%d%H%M%S)_widgets.sql"
```

Keep applied SQLite migrations unchanged. A migration adds compatible schema changes within its file's owner.
The write transaction applies changes and records their versions together in `schema_migrations`. The PostgreSQL
versions imported during the switch are retained in `legacy_schema_migrations`.

A table goes with the last code that uses it: `TestEveryTableIsNamedByCode` fails for one that no code names. Drop it
in the release after the one that stopped using it, because a rollback starts the previous build on the migrated file,
and ask the owner first: the rows are theirs. The test also names the tables the owner keeps although nothing uses them.

## Store implementation

- Store methods live in `server/internal/db/hubstore` (Hub tables) and `server/internal/db/managerstore` (Manager tables), built on the shared SQLite core in `server/internal/db`, using hand-written SQL through the Go SQLite driver.
- Route reads through the read pool. Route writes and compound read/write operations through the single
  writer and `d.Transaction(ctx, func(tx *db.Tx) error { ... })`. The writer acquires an immediate transaction
  before reading mutable state. Read connections take WAL snapshots for the duration of their queries.
- Bind structured data as JSON text and binary payloads as BLOBs. For JSON collections, use JSON functions
  and expression indexes on queried fields. Prefer `STRICT` tables and keep explicit JSON checks.
- Bind timestamps as Go `time.Time` values. The adapter stores them as UTC text with nine fractional digits.
  Use `persona_now()` for timestamps generated in SQL.
- A caller declares the narrow store interface it needs and asserts that `*hubstore.Store` or `*managerstore.Store` implements it.

## Settings and secrets

| Kind | Where it is stored |
| --- | --- |
| Manager settings | `settings`, with keys defined in `assistant/settings_registry.go` |
| Hub settings | `hub_settings` |
| Sealed settings | Encrypted values with keys listed in `db.SealedSettings` for key rotation |

The configuration and key files stay under their owning component's state directory. Keep the sealing keys with
the deployment when migrating or backing up either store.

`settings` stores bounded configuration. Store collections that grow with tasks or sessions in their own
tables.

## Tests

Use `dbtest` for temporary SQLite files and `scripts/test/server_test_env.py` for home and environment isolation.
Tests for both owners can use the combined migration set with a temporary file.
