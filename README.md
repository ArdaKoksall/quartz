# Quartz

Quartz initializes a PostgreSQL database from a `schema.quartz` file.

Edit the CLI and its implementation in this repository, then run `go run ../.. init` from [examples/basic](examples/basic/README.md) to test the current Go source against the example database.

`init` reads `config.quartz` and `.env` from the current workspace and generates `quartz/migrations/0_init/` from that workspace’s `quartz/schema.quartz`. `migration.sql` contains the SQL applied to the database. `migration.quartz` records `createdAt` in UTC, the migration `name`, and `createdBy`. Quartz uses `QUARTZ_MIGRATION_AUTHOR` from the shell when set, then the configured Git name, then the operating system username.

Subsequent runs reuse the saved SQL. A blank schema produces an empty SQL file and an empty database.

`quartz generate` reads the workspace schema and writes the typed Go client to `quartzgen/client.go`. For each table it generates `CreateOne`, and for tables with an `@id` or `@unique` field it also generates `UpdateOne` and `DeleteOne`. See the [basic Go example](examples/basic/main.go) for calls using the generated types.

Run `quartz panel` from a workspace to open its PostgreSQL database at [127.0.0.1:5556](http://127.0.0.1:5556). The panel lets you browse tables and views, inspect columns and records, and search, sort, or page through data in read-only mode.

```text
main.go           CLI entry point
internal/quartz/  Config, schema parsing, migrations, and the database panel
examples/basic/   PostgreSQL example workspace with config and schema
assets/           Project artwork
```
