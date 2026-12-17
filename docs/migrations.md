# PostgreSQL migrations

## Initial migration

On its first run, `quartz init` generates `quartz/migrations/0_init/migration.sql` and accompanying `migration.quartz` metadata. When the saved initial migration already exists, Quartz uses its SQL. Metadata records the UTC creation time and uses `QUARTZ_MIGRATION_AUTHOR`, the Git author name, or the operating system username in that order.

Use one Quartz workspace per database. Quartz plans against the connection's current PostgreSQL schema and stores migration history in `quartz_meta.migrations`.

## Follow-up migrations

`quartz migrate plan <name>` compares declared enums, tables, columns, defaults, foreign keys, checks, and indexes with the development database after all checked-in migrations are applied. By default it drafts safe additive changes (plus Quartz-managed `CHECK` constraint sync):

- New enums and new values added to existing enums
- New tables (including defaults, foreign keys with referential actions, `CHECK` constraints, and indexes)
- New nullable columns or new non-nullable columns with a `@default(...)`
- New foreign keys, `@index`, `@@index(...)`, and `@@unique(...)` constraints
- Added, updated, or removed Quartz-managed `CHECK` constraints (`@minLen`, `@maxLen`, `@pattern`, `@min`, `@max`, `@positive`, `@negative`, `@nonNegative`, and `@@check(...)`)

Pass `--allow-destructive` to also plan column alterations (nullability, defaults, types), dropped columns, dropped indexes, dropped tables, and dropped enums with explicit SQL warnings at the top of the drafted `migration.sql`.

Run `quartz migrate plan --dry-run` (optionally with `--allow-destructive`) to preview SQL on stdout without creating a migration directory. Use `quartz migrate diff` (or `--format sql`, `--exit-code`) to inspect drift without modifying anything.

For custom SQL (such as renames or data backfills), run `quartz migrate new <name>` (or `quartz migrate new --with-down <name>` to also create a `down.sql` rollback script). Comment-only non-zero migrations are rejected before applying so untouched stubs are never silently recorded.

For rapid local iteration:
- `quartz migrate dev [name]` validates, applies pending migrations, drafts and applies any new migration, and regenerates the Go client in one step.
- `quartz db push [--dry-run] [--accept-data-loss]` pushes `quartz/schema.quartz` directly to a development database without creating migration files.

## Reset, drop, truncate, and seed

- `quartz db reset` (alias: `quartz migrate reset`) drops and recreates the database, re-applies all migrations, and runs `quartz/seed.sql` if present.
- `quartz db reset --hard` additionally removes all local `quartz/migrations/*` directories, regenerates a fresh `0_init` from `quartz/schema.quartz`, applies it, seeds if present, and regenerates the Go client.
- `quartz db reset --schema-only` wipes the current schema and `quartz_meta` in place for managed PostgreSQL environments where the role cannot drop/create databases.
- `quartz db drop` drops the configured database (refusing `postgres`, `template0`, and `template1`).
- `quartz db truncate [table...]` truncates tables with `RESTART IDENTITY CASCADE`.
- `quartz db seed [--file <path>]` runs a SQL seed script transactionally.

All destructive commands require interactive confirmation unless `--force` (`-f`) is passed (Prisma style). On `db drop` and `db reset`, `--force` also terminates active PostgreSQL sessions via `WITH (FORCE)`.

## Introspect an existing database

Run `quartz introspect` to generate a Quartz schema from the current PostgreSQL database and print it to stdout, or `quartz introspect --write` to write the configured schema file directly.

## Apply, rollback, verify, and resolve

`quartz migrate status` shows pending and applied migrations. `quartz migrate apply` applies pending files to an existing database in numeric order. `quartz migrate verify [--offline]` checks local structure and database checksums.

An application run acquires a PostgreSQL session advisory lock, verifies the applied history against local files, and executes each pending migration in its own transaction together with its history record. Running one transaction per migration ensures committed DDL (such as `ALTER TYPE ... ADD VALUE`) is visible to subsequent migrations. For statements that PostgreSQL forbids inside transactions (like `CREATE INDEX CONCURRENTLY`), add `-- quartz:no-transaction` at the top of `migration.sql`.

To roll back applied migrations that include a `down.sql` file, run `quartz migrate down [--steps N] [--force]`. For released production changes, forward migrations remain the safest default.

To reconcile manual database interventions with `quartz_meta.migrations`, use `quartz migrate resolve --applied <name>` or `quartz migrate resolve --unapply <name>`.

## Adopt a pre-0.1.0 database

If trustworthy records confirm that the original `0_init` SQL already ran, `quartz migrate baseline` records it without rerunning it. Review the target database and saved SQL first, then use `quartz migrate status` and continue with the normal workflow. See [Troubleshooting](troubleshooting.md) for common edge cases.
