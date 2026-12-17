# Quartz

Quartz is a schema and data toolkit for Go and PostgreSQL. Describe tables in a `.quartz` file, review the SQL migrations, manage database lifecycles, and generate a typed client backed by [pgx](https://github.com/jackc/pgx). The local Quartz Panel lets you browse tables, views, enums, foreign keys, migrations, and run read-only SQL queries.

## Install

Download a CLI archive from [GitHub Releases](https://github.com/ArdaKoksall/quartz/releases), extract it, and put the `quartz` executable on your `PATH`. With Go 1.27 or later, you can install the tagged version directly.

```sh
go install github.com/ArdaKoksall/quartz@v0.4.0
quartz --version
```

Or pin Quartz per repository with `go tool`:

```sh
go get -tool github.com/ArdaKoksall/quartz@v0.4.0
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

Run these commands from your Go module root (or pass `-C <dir>`). Set `DATABASE_URL` in the shell or copy `.env.example` to `.env` and edit the connection string. Keep `.env` out of Git.

```sh
quartz scaffold
quartz validate
quartz init
quartz generate
quartz doctor
```

`scaffold` creates a starter schema and fills in missing workspace files. `validate` checks the configuration, schema, and generated Go names offline. `init` creates the configured database if needed and applies its migrations. `doctor` runs workspace, connectivity, migration, drift, and client freshness checks. The PostgreSQL role needs `CREATEDB` when the database is absent and migration privileges on the target database.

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

The [schema reference](docs/schema.md) covers scalar types, nulls, keys, foreign keys, field constraints, and `@@check(...)` expressions. Optional `config.quartz` keys (`schema`, `migrations`, `output`, `seed`) and all commands are documented in the [CLI command reference](docs/commands.md).

## Evolve and manage the database

Edit `quartz/schema.quartz`, then draft and apply migrations against an up-to-date development database. Review any generated `migration.sql` before applying it.

```sh
quartz validate
quartz fmt
quartz migrate plan --dry-run
quartz migrate plan add_posts        # or --allow-destructive for drops/alters
quartz migrate status
quartz migrate apply
quartz migrate diff                  # inspect schema vs. database drift
quartz generate
```

Or use the single-command dev loop and database lifecycle commands:

```sh
quartz migrate dev add_posts         # validate, apply pending, plan, apply, generate
quartz db push                       # prototype directly against dev DB without migrations
quartz db seed                       # run quartz/seed.sql
quartz db truncate                   # clear table rows (RESTART IDENTITY CASCADE)
quartz db reset                      # drop, recreate, re-apply migrations, and seed
quartz db reset --hard               # also wipe local migrations and regenerate 0_init
quartz db reset --schema-only        # wipe current schema in place (for managed Postgres)
quartz db drop                       # drop the configured database (pass --force to skip prompt)
```

- Planning supports new enums, enum value additions, new tables, nullable columns, non-nullable columns with `@default(...)`, foreign keys (including `onDelete`/`onUpdate` actions), indexes (`@index`, `@@index`, `@@unique`), and adding, updating, or removing Quartz-managed `CHECK` constraints. Pass `--allow-destructive` to also plan column alterations, drops, and table/index removals, or scaffold custom SQL (with optional `down.sql` for `quartz migrate down`) via `quartz migrate new [--with-down] <name>`.
- To adopt an existing database, run `quartz introspect` (or `quartz introspect --write`).
- Commit the schema, the migration directories, and any generated client tracked by your project. Run `quartz migrate apply` with the same migration files in other environments. See the [migration guide](docs/migrations.md), [CLI command reference](docs/commands.md), and [troubleshooting guide](docs/troubleshooting.md).

## Use the Go client

`quartz generate` writes `quartzgen/client.go` inside your module. Import it from your module and pass a pgx connection, pool, or transaction to `quartzgen.New`.

```go
client := quartzgen.New(pool)
users, err := client.User.FindMany(ctx, quartzgen.UserFindMany{
    Where: quartzgen.UserWhere(
        quartzgen.UserFieldEmail.EndsWith("@example.test"),
        quartzgen.UserFieldNickname.IsNotNull(),
    ),
    OrderBy: []quartzgen.UserOrderBy{{Field: quartzgen.UserFieldID, Direction: quartzgen.Desc}},
    Limit:   10,
})
```

All tables get `CreateOne`, `CreateMany`, `CreateManySkipDuplicates`, `FindMany`, `FindFirst`, `Count`, and `DeleteMany` (plus `UpdateMany` for tables with columns), along with `<Model>Create.Validate()` and `<Model>Update.Validate()`. Tables with an `@id`, `@unique`, or composite `@@unique(...)` key also get `FindOne`, `Exists`, `UpdateOne`, `UpsertOne`, and `DeleteOne`. Filter with struct equality (`UserFilter{Email: &email}`) or composable typed conditions (`UserWhere`, `UserAnd`, `UserOr`, `UserNot`, and field operators `.Eq`, `.Neq`, `.Gt`, `.Gte`, `.Lt`, `.Lte`, `.In`, `.NotIn`, `.Contains`, `.IContains`, `.StartsWith`, `.EndsWith`, `.IsNull`, `.IsNotNull`). Validation and database failures return structured `*quartzgen.Error` values (while still unwrapping `pgx.ErrNoRows` and `*pgconn.PgError`) — see [Client errors and validation](docs/errors.md). Use `quartzgen.Transaction(ctx, pool, func(tx *quartzgen.Client) error { ... })`, `client.WithTx(tx)`, or `client.DB()` for transactions and raw queries.

Run `quartz panel` (or `quartz panel --port 8080`) to browse tables, views, columns, indexes, check constraints, enums, foreign-key relationships, migration history, and run read-only SQL queries with CSV/JSON export and light/dark themes.

## Editors and development

- [VS Code](editors/vscode/README.md) supports syntax highlighting, snippets, bracket matching, problem matching, and Command Palette actions (`validate`, `fmt`, `generate`, `doctor`, `migrate status/apply/diff`, `panel`).
- [GoLand](editors/goland/README.md) supports highlighting, bracket matching, line/block comment toggling, and the Quartz file icon.
- [Contributing](CONTRIBUTING.md) explains the repository layout and test commands. [Releasing](docs/releasing.md) covers release packages, checks, and publication. [Changelog](CHANGELOG.md) records release history.

Quartz uses the [MIT License](LICENSE).
