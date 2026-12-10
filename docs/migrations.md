# PostgreSQL migrations

## Initial migration

On its first run, `quartz init` generates `quartz/migrations/0_init/migration.sql` and accompanying `migration.quartz` metadata. When the saved initial migration already exists, Quartz uses its SQL. Metadata records the UTC creation time and uses `QUARTZ_MIGRATION_AUTHOR`, the Git author name, or the operating system username in that order.

Use one Quartz workspace per database. Quartz plans against the connection's current PostgreSQL schema and stores migration history in `quartz_meta.migrations`.

## Follow-up migrations

`quartz migrate plan <name>` compares declared enums, tables, columns, defaults, foreign keys, and indexes with the development database after all checked-in migrations are applied. It writes the next numbered directory when it finds supported additions:

- New enums and new values added to existing enums
- New tables (including defaults, foreign keys with referential actions, `CHECK` constraints, and indexes)
- New nullable columns or new non-nullable columns with a `@default(...)`
- New foreign keys, `@index`, `@@index(...)`, and `@@unique(...)` constraints
- Added, updated, or removed Quartz-managed `CHECK` constraints (`@minLen`, `@maxLen`, `@pattern`, `@min`, `@max`, `@positive`, `@negative`, `@nonNegative`, and `@@check(...)`)

Run `quartz migrate plan --dry-run` to preview the planned SQL on stdout without creating a migration directory. Open any drafted `migration.sql` before applying it.

For a change that needs custom SQL (such as renames, drops, type changes, or backfills), run `quartz migrate new <name>` to create the next numbered migration directory and edit its `migration.sql`. Follow-up metadata is optional when writing files by hand. Keep the final definition in `quartz/schema.quartz` in sync with the SQL.

Planning examines enums and tables declared in the current schema. Quartz reports the specific mismatch when an existing column differs from the schema, and entire-table removals require authored SQL. The planner uses actual PostgreSQL state, so use a development database built from the committed migrations when drafting changes.

## Introspect an existing database

Run `quartz introspect` to generate a Quartz schema from the current PostgreSQL database and print it to stdout, or `quartz introspect --write` to write `quartz/schema.quartz` directly.

## Apply and deploy

`quartz migrate status` shows pending and applied migrations. `quartz migrate apply` applies pending files to an existing database in numeric order. Use `quartz init` when the database also needs to be created.

An application run takes a PostgreSQL advisory lock, verifies the applied history against the local files, and applies the pending batch in one transaction together with its history records. Use transactional PostgreSQL statements and let Quartz manage the transaction. Migrations require PostgreSQL's PL/pgSQL language, which is enabled by default. A failed batch can be fixed and retried. After applying a migration, keep its directory and SQL unchanged. Line endings are normalized to LF for checksums and execution.

To reverse a released change, write a new forward migration that restores the desired state. Back up data before deploying changes that remove or rewrite it.

## Adopt a pre-0.1.0 database

If trustworthy records confirm that the original `0_init` SQL already ran, `quartz migrate baseline` records it without rerunning it. This is especially important when the saved migration contains inserts or other statements that cannot run twice. Review the target database and saved SQL first, then use `quartz migrate status` and continue with the normal workflow.
