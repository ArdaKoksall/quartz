# Changelog

## 0.4.0

### New CLI commands & workflows
- Add database lifecycle commands under `quartz db`: `db create`, `db drop [--force]`, `db reset [--hard] [--schema-only] [--force] [--skip-seed] [--skip-generate]` (with `migrate reset` alias), `db truncate [--force] [table...]`, `db seed [--file <path>]`, `db exec (--file | --sql | --stdin) [--no-tx]`, and `db push [--dry-run] [--accept-data-loss]`. Destructive commands enforce interactive confirmation unless `--force` (`-f`) is given and refuse to drop PostgreSQL system databases (`postgres`, `template0`, `template1`).
- Expand `quartz migrate` with `migrate dev [name]`, `migrate diff [--format text|sql] [--exit-code]`, `migrate down [--steps N] [--force]` (with `migrate new --with-down <name>`), `migrate resolve (--applied | --unapply) <name>`, `migrate verify [--offline]`, and `migrate plan --allow-destructive` for planning column alterations and drops with safety warnings.
- Add `quartz doctor` for full workspace, PostgreSQL connectivity/privilege, migration checksum, drift, and generated client diagnostics.
- Add global `-C <dir>` / `--dir <dir>` workspace directory flag and optional `config.quartz` keys (`schema`, `migrations`, `output`, `seed`).
- Support `-- quartz:no-transaction` header directive for migrations requiring non-transactional PostgreSQL DDL (such as `CREATE INDEX CONCURRENTLY`).
- Add [CLI command reference](docs/commands.md) and [Troubleshooting & PostgreSQL Notes](docs/troubleshooting.md).

### Generated Go client (`quartzgen`)
- Add composite `@@unique(...)` selectors (`<Model>By<A>And<B>`, `<Model>Key<A>And<B>`) for `FindOne`, `Exists`, `UpdateOne`, `UpsertOne`, and `DeleteOne`.
- Add composable typed filter conditions (`<Model>Where`, `<Model>And`, `<Model>Or`, `<Model>Not`, and `<Model>Field` operators `.Eq`, `.Neq`, `.Gt`, `.Gte`, `.Lt`, `.Lte`, `.In`, `.NotIn`, `.Contains`, `.IContains`, `.StartsWith`, `.EndsWith`, `.IsNull`, `.IsNotNull`) while keeping equality struct filters 100% backward compatible.
- Add `CreateManySkipDuplicates`, `quartzgen.Transaction(ctx, db, fn)`, and `client.DB()`.

### Quartz Panel
- Add a read-only **SQL Query** runner (`POST /api/query`), **Schema & Enums** overview (`GET /api/schema`) with clickable foreign-key relationships, and full-table streaming CSV/JSON export (`GET /api/tables/{id}/export`).

### Bug fixes
- Fix single-column `@@unique(col)` causing false `unique constraint changed` errors in `quartz migrate plan`, and reject redundant 1-column `@@unique`/`@@index` duplicates against `@id`/`@unique`/`@index`.
- Fix `stripPGTypeCast` truncating parenthesized negative defaults like `('-5.5'::numeric)` and `('-1'::bigint)`.
- Fix generated Go compilation collisions for tables named `WithTx`, columns named `validate`/`Validate`, and colliding `@pattern` variable names across tables.
- Fix `quartz introspect` + `quartz migrate plan` compatibility for `SERIAL`/`BIGSERIAL` (`nextval(...)`) and `GENERATED ALWAYS AS IDENTITY` columns.
- Run each pending migration in its own transaction under a PostgreSQL session advisory lock (`pg_advisory_lock`) so `ALTER TYPE ... ADD VALUE` commits before subsequent migrations, and detect unsafe same-migration enum default/check usage (`SQLSTATE 55P04`).
- Restrict automatic `CHECK` constraint drops in `quartz migrate plan` to Quartz-managed constraint names so custom `chk_*` constraints are preserved.
- Validate `Decimal`, `UUID`, and `Json` literal defaults and `@@check` literals offline, reject non-SQL hex/underscore numeric literals (`0x10`, `1_000`), compare `Json` defaults canonically and `UUID` defaults case-insensitively in planning, and map literal `UUID` defaults in `introspect`.
- Fix `stripPGCastTokens` on schema-qualified casts (e.g. `::public."Role"`) and array casts.
- Harden `quartz introspect` to validate numeric check bounds and foreign key targets before emitting `.quartz`, warn on composite PKs (mapped to `@@unique`), secondary FKs, and invalid Quartz identifiers, and avoid inventing defaults for fallback types.
- Pre-validate all rows upfront in `CreateMany` before inserting, emit index-friendly `IS NULL` / `= $N` instead of `IS NOT DISTINCT FROM` for nullable filters, and match PostgreSQL semantics for `UUID` and `Json` equality in Go-side `@@check` validation.
- Reject comment-only non-zero SQL migrations so untouched `quartz migrate new` templates cannot be silently applied.
- Fix brace-depth tracking in `formatPreservingComments` for `/* comment */ }`, case-insensitive/port-80 `allowedPanelHost`, empty-search `WHERE` overhead in Panel, `migrate plan --dry-run <name>` argument handling, subcommand-specific CLI error prefixes, `QUARTZ_TEST_GO` support in integration tests, and macOS `.app` SDK resolution in `editors/goland/build.py`.

### Editors
- Update VS Code extension and GoLand plugin to `0.4.0`: add highlighting for new `config.quartz` keys (`schema`, `migrations`, `output`, `seed`) and scientific notation numbers, add GoLand `//` and `/* ... */` comment toggling (`QuartzCommenter`), expand VS Code Command Palette actions and snippets, and broaden the VS Code problem matcher across all CLI commands.

## 0.3.0

- Add first-class schema constraints for fields (`@minLen`, `@maxLen`, `@pattern`, `@min`, `@max`, `@positive`, `@negative`, `@nonNegative`) and table-level `@@check(...)` expressions, emitting named PostgreSQL `CHECK` constraints with offline validation in `quartz validate` and canonical formatting in `quartz fmt`.
- Upgrade `quartz migrate plan` to automatically plan adding, updating, and removing Quartz-managed `CHECK` constraints, and upgrade `quartz introspect` to reverse-map PostgreSQL `CHECK` constraints back into `.quartz` field attributes and `@@check(...)` directives.
- Add Go-side `<Model>Create.Validate()` and `<Model>Update.Validate()` methods (called automatically by write operations) and structured `*quartzgen.Error` responses with typed `ErrorCode` constants (`CodeValidation`, `CodeNotFound`, `CodeUniqueViolation`, `CodeForeignKey`, `CodeCheckViolation`, `CodeNotNull`, `CodeInvalidInput`, `CodeDatabase`), `AsError`, and `IsCode` helpers, plus the [Client errors and validation](docs/errors.md) reference.
- Display table `CHECK` constraints in Quartz Panel's Columns schema view (`/api/tables/<id>`).
- Update the VS Code extension and GoLand plugin to `0.3.0` with highlighting and snippets for constraints, `@@check(...)`, `null`, numbers, and operators.

## 0.2.0

- Expand the schema language with `BigInt`, `Decimal`, `UUID`, `Bytes`, `Json` (`jsonb`), PostgreSQL `enum` declarations, rich `@default(...)` expressions (`now()`, `uuid()`, literal booleans/numbers/strings/enums), `@references(..., onDelete, onUpdate)`, and single or composite indexes (`@index`, `@@index`, `@@unique`).
- Upgrade `quartz migrate plan` to handle enums, enum value additions, non-nullable columns with `@default(...)`, foreign key actions, and indexes, with `--dry-run` preview and clearer mismatch diagnostics.
- Add `quartz fmt [--check]`, `quartz introspect [--write]`, `quartz migrate new <name>`, and configurable `--port`/`--addr` flags for `quartz panel`.
- Enhance the generated `quartzgen` client with `Exec`/`Query`/`QueryRow` in `DB`, `WithTx`, typed `OrderBy`, `FindFirst`, `Count`, `Exists`, `CreateMany`, `UpdateMany`, `DeleteMany`, `UpsertOne`, enum `Valid()` helpers, and a raised `FindMany` limit ceiling (`1000`).
- Upgrade Quartz Panel with exact total row counts, sidebar row estimates, FK/Unique/Index inspection with clickable FK links, a Migration History view (`/api/migrations`), CSV/JSON export, light/dark themes, `localhost` Host support, and zero-column table handling.
- Fix comment parsing in `config.quartz`, migration directory permissions (`0755`), and optional metadata handling in `0_init`.
- Update the VS Code extension and GoLand plugin for the expanded `.quartz` language.

## 0.1.0

- Scaffold and validate PostgreSQL workspaces and display the CLI version.
- Define integer, string, boolean, floating-point, timestamp, and nullable fields with identity, unique, and foreign key constraints.
- Draft additive SQL migrations and track ordered, checksummed history. Adopt existing databases with a baseline for an already-applied initial migration.
- Generate a pgx-backed client with typed creation, unique lookup, filtered lists, update, and delete.
- Browse database tables and views in the read-only local panel.
- Install the VS Code extension from a VSIX and use the updated GoLand plugin.
