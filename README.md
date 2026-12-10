# Quartz

Quartz is a schema and data toolkit for Go and PostgreSQL. Describe tables in a `.quartz` file, review the SQL migrations, and generate a typed client backed by [pgx](https://github.com/jackc/pgx). The local Quartz Panel lets you browse tables, views, and records.

## Install

Download a CLI archive from [GitHub Releases](https://github.com/ArdaKoksall/quartz/releases), extract it, and put the `quartz` executable on your `PATH`. With Go 1.27 or later, you can install the tagged version directly.

```sh
go install github.com/ArdaKoksall/quartz@v0.3.0
quartz --version
```

Or pin Quartz per repository with `go tool`:

```sh
go get -tool github.com/ArdaKoksall/quartz@v0.3.0
go tool quartz --version
```

In a source checkout, run `go install .` from the repository root.

## Try the example

Run these commands from a checkout with Go and Docker Compose installed.

```sh
cd examples/basic
test -f .env || cp .env.example .env
docker compose up -d --wait
go run ../.. init
go run ../.. generate
go run . create alice@example.test
```

Pass the ID printed by `create` to `go run . find <id>`. Run `go run ../.. panel` and open [127.0.0.1:5556](http://127.0.0.1:5556) to browse the same data. The [example guide](examples/basic/README.md) also covers update, delete, and GoLand.

## Start a workspace

Run these commands from your Go module root. Set `DATABASE_URL` in the shell or copy `.env.example` to `.env` and edit the connection string. Keep `.env` out of Git.

```sh
quartz scaffold
quartz validate
quartz init
quartz generate
```

`scaffold` creates a starter schema and fills in missing workspace files. `validate` checks the configuration, schema, and generated Go names offline. `init` creates the configured database if needed and applies its migrations. The PostgreSQL role needs `CREATEDB` when the database is absent and migration privileges on the target database.

```quartz
table User {
  Int id: @id @default(autoinc())
  String email: @unique @minLen(5) @maxLen(254)
  String? nickname: @maxLen(64)
}

table Post {
  Int id: @id @default(autoinc())
  Int authorId: @references(User.id)
  String title
  DateTime publishedAt
}
```

The [schema reference](docs/schema.md) covers scalar types, nulls, keys, foreign keys, field constraints, and `@@check(...)` expressions.

## Evolve the database

Edit `quartz/schema.quartz`, then draft additions against an up-to-date development database. Review the generated `migration.sql` before applying it.

```sh
quartz validate
quartz fmt
quartz migrate plan --dry-run
quartz migrate plan add_posts
quartz migrate status
quartz migrate apply
quartz generate
```

- Planning supports new enums, enum value additions, new tables, nullable columns, non-nullable columns with `@default(...)`, foreign keys (including `onDelete`/`onUpdate` actions), indexes (`@index`, `@@index`, `@@unique`), and adding, updating, or removing `CHECK` constraints (`@minLen`, `@maxLen`, `@pattern`, `@min`, `@max`, `@positive`, `@negative`, `@nonNegative`, `@@check`). Renames, drops, type changes, and data backfills can be scaffolded with `quartz migrate new <name>` and authored in SQL.
- To adopt an existing database, run `quartz introspect` (or `quartz introspect --write`).
- Commit the schema, the migration directories, and any generated client tracked by your project. Run `quartz migrate apply` with the same migration files in other environments. See the [migration guide](docs/migrations.md) for directory conventions, deployment, and upgrades from earlier checkouts.

## Use the Go client

`quartz generate` writes `quartzgen/client.go` inside your module. Import it from your module and pass a pgx connection, pool, or transaction to `quartzgen.New`.

```go
client := quartzgen.New(pool)
email := "alice@example.test"
users, err := client.User.FindMany(ctx, quartzgen.UserFindMany{
    Where: quartzgen.UserFilter{Email: &email},
    Limit: 10,
})
```

All tables get `CreateOne`, `CreateMany`, `FindMany`, `FindFirst`, `Count`, and `DeleteMany` (plus `UpdateMany` for tables with columns), along with `<Model>Create.Validate()` and `<Model>Update.Validate()`. Tables with an `@id` or `@unique` field also get `FindOne`, `Exists`, `UpdateOne`, `UpsertOne`, and `DeleteOne`. `FindMany` combines equality filters with AND, supports typed `OrderBy`, and accepts a limit and offset (default 50, maximum 1000). Validation and database failures return structured `*quartzgen.Error` values with inspectable error codes (while still unwrapping `pgx.ErrNoRows` and `*pgconn.PgError`) — see [Client errors and validation](docs/errors.md). Pass a transaction to `quartzgen.New(tx)` or `client.WithTx(tx)` for multi-step atomic operations.

Run `quartz panel` (or `quartz panel --port 8080`) to browse tables, views, columns, indexes, check constraints, foreign keys, and migration history in the local read-only panel with CSV/JSON export and light/dark themes.

## Editors and development

- [VS Code](editors/vscode/README.md) supports syntax highlighting, snippets, bracket matching, and commands for validation and generation.
- [GoLand](editors/goland/README.md) supports highlighting, bracket matching, and the Quartz file icon.
- [Contributing](CONTRIBUTING.md) explains the repository layout and test commands. [Releasing](docs/releasing.md) covers release packages, checks, and publication. [Changelog](CHANGELOG.md) records release history.

Quartz uses the [MIT License](LICENSE).
