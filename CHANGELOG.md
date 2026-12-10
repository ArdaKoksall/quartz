# Changelog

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
