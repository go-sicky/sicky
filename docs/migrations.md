# Database Migrations

Sicky applies versioned migrations through `github.com/uptrace/bun/migrate`. It
reads the same `sicky.infra.bun` block as the service and never starts the
servers or the Manager.

There are two kinds of migration file:

- **SQL** (`<stamp>_<name>.up.sql` / `.down.sql`) — run by `sicky migrate` and
  by the generated `cmd/migrate`.
- **Go** (`<stamp>_<name>.go`) — registered from the project's own
  `migrations/migrations.go`, so they can only run inside the project:
  `go run ./cmd/migrate up`. `sicky migrate` stays SQL-only because the CLI is
  a separate binary and cannot import the project's packages. It can still
  *write* a Go migration: `sicky migrate create --go add_users`.

## Choosing an approach

| Approach | Lives in | Applied by | Good for | Limits |
| --- | --- | --- | --- | --- |
| Versioned SQL per dialect | `migrations/*.up.sql`, `*.down.sql` | `sicky migrate up` / `go run ./cmd/migrate up` | reviewable diffs, raw DDL, one dialect per project | no compile-time coupling to models; hand-edit for another dialect |
| Go migration (Bun builders) | `migrations/<stamp>_<name>.go` | `go run ./cmd/migrate up` | data backfills, loops, conditional DDL, typed `bun.NewCreateTable()` | must be run by the project; not visible to `sicky migrate` |
| Bun auto-diff / `InitDB` | application code (`--initdb`) | the service binary | local development bootstrap, tests | no history, no rollback, not for production |
| External tools (golang-migrate, Atlas, Flyway, …) | their own format | their own binary | teams already standardized on one, multi-dialect | separate toolchain; not integrated with `sicky migrate` |

`--initdb` remains a development shortcut. Use a versioned migration (SQL or
Go) for anything a production database must keep.

## Layout

```text
migrations/
  20261207100247_key.up.sql
  20261207100247_key.down.sql
  20261207104500_add_owner.go     # Go migration, registered in migrations.go
  migrations.go                   # var Migrations = migrate.NewMigrations(...)
```

The file name must start with 1–14 digits, followed by `_` and a lowercase
name; Bun sorts migrations by that prefix and stores it as the migration ID.
For a Go migration the timestamp comes from the file name too — the function
names (`up`, `down`) do not matter, so do not rename the file after it has been
applied. Every SQL migration has both an `up` and a `down` file.

## Commands

```bash
sicky migrate up       # apply every pending SQL migration
sicky migrate status   # show applied/pending
sicky migrate down     # roll back the last applied group
sicky migrate create add_users
sicky migrate create --go add_users   # writes migrations/<stamp>_add_users.go
```

`up` and `down` create Bun's migration and lock tables, take the advisory lock,
run the group, and release the lock. `status` initializes those tables if they
are absent, then reads state; it does not run a migration.

`create --go` requires `migrations/migrations.go` (the file `sicky new` writes);
it refuses to leave a Go file that cannot compile in a package without the
`Migrations` variable.

## The generated `cmd/migrate`

Every standard project gets `cmd/migrate` and `migrations/migrations.go`. The
command accepts the same subcommands and flags, plus `--go` for `create`:

```bash
go run ./cmd/migrate up
go run ./cmd/migrate down
go run ./cmd/migrate status
go run ./cmd/migrate create add_users
go run ./cmd/migrate create --go add_users
go run ./cmd/migrate status --config config --config-type json --dir migrations
```

It loads `config.json` through `sicky.Init` + `sicky.ConfigUnmarshal`,
initializes Bun through `infra.InitBun`, and runs
`migrate.New(infra.GetBun(), "migrations", migrate.WithMigrations(migrations.Migrations))`.
Passing the project's set is what adds its Go migrations to the discovered SQL
files; Bun merges the two by migration name, so a project can mix both kinds and
the timestamp prefix keeps the order. `create` needs no database and no config
file.

Same rule as `sicky migrate`: `up`/`down`/`status` need a reachable
`sicky.infra.bun`.

## Dialects

`sicky generate model --dialect <name>` (default `postgres`) renders the
migration pair for the project's Bun driver. `sicky new --model` always writes
PostgreSQL. An unknown dialect fails generation before any file is written.

| Dialect | `id` | `name` | timestamps | index `IF NOT EXISTS` |
| --- | --- | --- | --- | --- |
| `postgres` | `UUID PRIMARY KEY` | `TEXT` | `TIMESTAMPTZ DEFAULT current_timestamp` | yes |
| `mysql` | `CHAR(36)` | `VARCHAR(255)` | `DATETIME(6) DEFAULT CURRENT_TIMESTAMP(6)` | no |
| `sqlite` | `TEXT PRIMARY KEY` | `TEXT` | `DATETIME DEFAULT CURRENT_TIMESTAMP` | yes |
| `mssql` | `UNIQUEIDENTIFIER PRIMARY KEY` | `NVARCHAR(255)` | `DATETIME2 DEFAULT SYSUTCDATETIME()` | no |
| `dameng` | `VARCHAR(36) PRIMARY KEY` | `VARCHAR(255)` | `TIMESTAMP DEFAULT CURRENT_TIMESTAMP` | no |

Notes:

- SQL Server has no `CREATE TABLE IF NOT EXISTS` either, so its migration
  renders a plain `CREATE TABLE`.
- MySQL identifiers are backtick-quoted in both files; with `ANSI_QUOTES` off a
  `"table"` is a string literal and the statement is a syntax error.
- `down` is `DROP TABLE IF EXISTS` for every dialect.
- DaMeng follows Oracle index syntax, so its `CREATE INDEX` has no
  `IF NOT EXISTS`.
- No dialect uses a database-side UUID function: the generated model's
  `Create` calls `EnsureID`, which assigns a UUID in Go when the field is nil.
  That removes the PostgreSQL `uuid-ossp` dependency and makes the same model
  work on every driver. The migration pair declares the primary key without a
  default for the same reason.
- `--initdb`/`InitDB` is a development bootstrap built from Bun's model schema.
  `sicky generate model --dialect` also renders the matching `bun` tags
  (`type:uuid`, `type:char(36)`, `type:text`, `type:uniqueidentifier`,
  `type:varchar(36)`) and the dialect's identifier quoting, so `InitDB` produces
  the same column types as the migration; MySQL, SQL Server and DaMeng skip
  `CREATE INDEX IF NOT EXISTS`, which they do not support.

## Safety

- Review generated SQL (and generated Go) before applying it to production.
- Keep a backup; `down` executes the recorded down file.
- A failed migration returns a non-zero exit status and leaves the lock to be
  cleaned by the next successful `up`/`down`; investigate the database before
  retrying.
