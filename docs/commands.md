# CLI command reference

All Quartz commands accept an optional global workspace flag before the command:

```sh
quartz -C path/to/workspace <command>
quartz --dir path/to/workspace <command>
```

## Workspace configuration (`config.quartz`)

`config.quartz` requires `databaseUrl` and supports optional path overrides:

```quartz
databaseUrl: env("DATABASE_URL")
schema: "quartz/schema.quartz"
migrations: "quartz/migrations"
output: "quartzgen/client.go"
seed: "quartz/seed.sql"
```

## Workspace & generation commands

| Command | Description |
| --- | --- |
| `quartz scaffold` | Create starter workspace files (`config.quartz`, `.env.example`, `.gitignore`, `quartz/schema.quartz`) without overwriting existing files. |
| `quartz validate` | Validate `config.quartz`, `quartz/schema.quartz`, field/table constraints, defaults, and generated Go names offline. |
| `quartz fmt [--check]` | Format `quartz/schema.quartz` canonically. `--check` exits with code `1` if formatting changes are needed. |
| `quartz introspect [--write]` | Read the current PostgreSQL schema and print a `.quartz` schema to stdout (or write to the configured schema path with `--write`). |
| `quartz init` | Create the target database if absent, generate `0_init` if missing, and apply pending migrations. |
| `quartz generate` | Generate the typed Go client at the configured output path (`quartzgen/client.go`). |
| `quartz doctor` | Run end-to-end health checks covering config, schema, PostgreSQL connectivity/role privileges, migration checksums, schema drift, generated client freshness, and seed file presence. |
| `quartz panel [--port N \| --addr H:P]` | Launch the local read-only web UI (default `127.0.0.1:5556`) with table browser, schema/enums/FK overview, migration history, read-only SQL query runner, and CSV/JSON export. |

## Database lifecycle commands (`quartz db`)

Destructive commands (`db drop`, `db reset`, `db truncate`) require interactive confirmation by default (typing the database name for `db drop` and `db reset --hard`, or `y/N` for `db reset` and `db truncate`) and refuse to run non-interactively unless `--force` (`-f`) is passed. Protected PostgreSQL system databases (`postgres`, `template0`, `template1`) are never dropped.

| Command | Description |
| --- | --- |
| `quartz db create` | Create the configured PostgreSQL database if it does not exist, without creating or applying migrations. |
| `quartz db drop [--force]` | Drop the configured database. `--force` skips the confirmation prompt and terminates active connections via `DROP DATABASE ... WITH (FORCE)`. |
| `quartz db reset [--hard] [--schema-only] [--force] [--skip-seed] [--skip-generate]` | Drop and recreate the database, re-apply all migrations, and run `quartz/seed.sql` if present. Use `--schema-only` on managed PostgreSQL hosts where the role lacks `DROP DATABASE`/`CREATEDB`. Use `--hard` to also delete existing local `quartz/migrations/*`, regenerate a fresh `0_init` from `schema.quartz`, apply it, and regenerate the Go client. |
| `quartz db truncate [--force] [table...]` | Truncate all tables in the current schema (or specific listed tables) with `TRUNCATE TABLE ... RESTART IDENTITY CASCADE`, keeping schema and migration history intact. |
| `quartz db seed [--file <path>]` | Execute a SQL seed file (default: `seed` from `config.quartz`, or `quartz/seed.sql`) inside a single transaction. |
| `quartz db exec (--file <path> \| --sql <query> \| --stdin) [--no-tx]` | Execute ad-hoc SQL against the configured database without needing `psql`. Runs in a transaction by default; pass `--no-tx` for statements that cannot run inside a transaction block. |
| `quartz db push [--dry-run] [--accept-data-loss]` | Rapid-prototyping command: synchronize `quartz/schema.quartz` directly to the database without creating migration files. Pass `--dry-run` to preview SQL, and `--accept-data-loss` to allow destructive column/table changes. |

## Migration commands (`quartz migrate`)

| Command | Description |
| --- | --- |
| `quartz migrate plan [--dry-run] [--allow-destructive] [name]` | Draft SQL for schema changes against an up-to-date development database. Default mode is strictly additive (plus Quartz-managed `CHECK` constraint sync). Pass `--allow-destructive` to also plan column alterations, drops, and index/table removals with review warnings. |
| `quartz migrate new [--with-down] <name>` | Create an empty numbered SQL migration directory. Pass `--with-down` to also scaffold a `down.sql` rollback script. |
| `quartz migrate dev [name] [--allow-destructive] [--skip-generate]` | Single-command development loop: validates schema, initializes/applies pending migrations, drafts and applies a new migration if schema changed, and regenerates the Go client. |
| `quartz migrate status` | List all local migrations and whether each is `applied` or `pending`. |
| `quartz migrate apply` | Apply all pending migrations in numeric order, each in its own transaction under a PostgreSQL session advisory lock. |
| `quartz migrate down [--steps N] [--force]` | Roll back the last `N` applied migrations (default `1`) by executing each migration's `down.sql` in reverse order and removing its history record. |
| `quartz migrate reset [...]` | Alias for `quartz db reset` with identical flags (`--hard`, `--schema-only`, `--force`, `--skip-seed`, `--skip-generate`). |
| `quartz migrate diff [--format text\|sql] [--exit-code]` | Read-only drift detection comparing `quartz/schema.quartz` against the live PostgreSQL database. Pass `--exit-code` to exit with code `1` when drift is detected (ideal for CI). |
| `quartz migrate resolve (--applied <name> \| --unapply <name>)` | Manually record an already-applied migration in `quartz_meta.migrations` or remove a migration entry during manual recovery. |
| `quartz migrate verify [--offline]` | Verify local migration directory names, ordering, non-empty SQL, and (unless `--offline`) database history checksums. |
| `quartz migrate baseline` | Record an already-applied legacy `0_init` migration without executing it. |
