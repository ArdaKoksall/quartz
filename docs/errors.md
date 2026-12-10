# Client errors and validation

The generated `quartzgen` client validates inputs in Go before sending write queries and wraps PostgreSQL and `pgx` errors in a structured `*quartzgen.Error`. This lets your application inspect an error code and respond appropriately (for example, returning HTTP `400`, `404`, or `409`).

## Error structure

```go
type Error struct {
	Code       ErrorCode // Machine-readable classification (e.g. CodeNotFound)
	Table      string    // Table name when known (e.g. "User")
	Field      string    // Column/field name when known (e.g. "email")
	Constraint string    // PostgreSQL constraint name when known (e.g. "chk_User_email_minLen")
	Rule       string    // Validation rule that failed (e.g. "minLen", "max", "pattern", "enum", "check")
	Message    string    // Human-readable summary
	Err        error     // Underlying error (supports errors.Is / errors.As via Unwrap)
}
```

Use `quartzgen.AsError(err)` to extract the structured error, or `quartzgen.IsCode(err, code)` to check a specific code. Standard `errors.Is(err, pgx.ErrNoRows)` and `errors.As(err, &pgErr)` continue to work because `*quartzgen.Error` implements `Unwrap()`.

## Error codes

| Constant | String value | Meaning | Common triggers | Typical HTTP status |
| --- | --- | --- | --- | --- |
| `CodeValidation` | `VALIDATION_ERROR` | Client-side schema constraint check failed before hitting PostgreSQL. | `@minLen`, `@maxLen`, `@pattern`, `@min`, `@max`, `@positive`, `@negative`, `@nonNegative`, invalid enum value, or `@@check(...)` failure in `Validate()`, `CreateOne`, `CreateMany`, `UpdateOne`, `UpdateMany`, or `UpsertOne`. | `400 Bad Request` or `422 Unprocessable Entity` |
| `CodeNotFound` | `NOT_FOUND` | Expected a single row, but PostgreSQL returned none (`pgx.ErrNoRows`). | `FindOne`, `FindFirst`, `UpdateOne`, or `DeleteOne` when no matching row exists. | `404 Not Found` |
| `CodeUniqueViolation` | `UNIQUE_VIOLATION` | Value conflicts with a primary key or unique constraint (`SQLSTATE 23505`). | Duplicate `@id`, `@unique`, or `@@unique(...)` value on insert or update. | `409 Conflict` |
| `CodeForeignKey` | `FOREIGN_KEY_VIOLATION` | Foreign key reference failed (`SQLSTATE 23503`). | Inserting/updating a `@references(...)` column with a nonexistent parent, or deleting a parent row still referenced under `Restrict` / `NoAction`. | `400 Bad Request` or `409 Conflict` |
| `CodeCheckViolation` | `CHECK_VIOLATION` | PostgreSQL rejected a `CHECK` constraint (`SQLSTATE 23514`). | A database-side `CHECK` or cross-column `@@check(...)` failed (for example, a partial `UpdateOne` where the other column only exists in the database, or a custom SQL `CHECK`). | `400 Bad Request` or `422 Unprocessable Entity` |
| `CodeNotNull` | `NOT_NULL_VIOLATION` | A required column received `NULL` (`SQLSTATE 23502`). | Database rejected a `NULL` write into a `NOT NULL` column. | `400 Bad Request` |
| `CodeInvalidInput` | `INVALID_INPUT` | Malformed input data or invalid client query argument (`SQLSTATE 22xxx` or client guard). | Invalid `UUID`, invalid `Json`, invalid `Decimal` string, invalid character/byte sequence (e.g. NUL byte in `String`, `SQLSTATE 22021`), out-of-range numeric literal, invalid enum text, empty unique selector, empty update, negative offset, or invalid `Limit` / `OrderBy`. | `400 Bad Request` |
| `CodeDatabase` | `DATABASE_ERROR` | Another PostgreSQL error not classified above. | Permission errors, missing tables, serialization failures, deadlocks, or custom database triggers. Inspect `errors.As(err, &pgErr)` for the raw SQLSTATE. | `500 Internal Server Error` |

Network, connection, and context cancellation errors (`context.Canceled`, `context.DeadlineExceeded`) are returned unwrapped so normal Go timeout/cancellation checks work directly.

## Validation rules (`Error.Rule`)

When `Code == CodeValidation`, `Error.Rule` identifies which schema constraint failed:

| `Rule` | Schema source |
| --- | --- |
| `minLen` | `@minLen(n)` on `String` (UTF-8 character count) or `Bytes` (byte count) |
| `maxLen` | `@maxLen(n)` on `String` (UTF-8 character count) or `Bytes` (byte count) |
| `pattern` | `@pattern("...")` on `String` |
| `min` | `@min(n)` on `Int`, `BigInt`, `Float`, or `Decimal` |
| `max` | `@max(n)` on `Int`, `BigInt`, `Float`, or `Decimal` |
| `positive` | `@positive` on `Int`, `BigInt`, `Float`, or `Decimal` |
| `negative` | `@negative` on `Int`, `BigInt`, `Float`, or `Decimal` |
| `nonNegative` | `@nonNegative` on `Int`, `BigInt`, `Float`, or `Decimal` |
| `enum` | Invalid member passed for a schema `enum` field |
| `check` | Table-level `@@check(...)` expression evaluated in Go |

## Handling errors in Go

```go
user, err := client.User.CreateOne(ctx, quartzgen.UserCreate{
	Email: email,
	Age:   age,
})
if err != nil {
	if qerr, ok := quartzgen.AsError(err); ok {
		switch qerr.Code {
		case quartzgen.CodeValidation, quartzgen.CodeCheckViolation, quartzgen.CodeInvalidInput, quartzgen.CodeNotNull:
			http.Error(w, qerr.Message, http.StatusBadRequest)
			return
		case quartzgen.CodeUniqueViolation:
			http.Error(w, "a record with that value already exists", http.StatusConflict)
			return
		case quartzgen.CodeForeignKey:
			http.Error(w, "referenced record does not exist", http.StatusBadRequest)
			return
		case quartzgen.CodeNotFound:
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
	}
	http.Error(w, "internal error", http.StatusInternalServerError)
	return
}
```

For quick checks against a single error code, use `quartzgen.IsCode`:

```go
user, err := client.User.FindOne(ctx, quartzgen.UserByID(id))
if quartzgen.IsCode(err, quartzgen.CodeNotFound) {
	http.Error(w, "user not found", http.StatusNotFound)
	return
}
```

## Standalone validation

Every `<Model>Create` and `<Model>Update` struct also exposes a `Validate() error` method. Write methods call it automatically before running SQL, and you can also call it yourself before starting a transaction or touching the database:

```go
input := quartzgen.UserCreate{
	Email: "a@b",
	Age:   -1,
}
if err := input.Validate(); err != nil {
	// Returns *quartzgen.Error with Code == CodeValidation
	return err
}
```

For table-level `@@check(...)` constraints:
- On `Create`, Quartz evaluates the expression in Go whenever all referenced fields are supplied (fields omitted to use a PostgreSQL `@default(...)` are enforced by PostgreSQL).
- On `Update`, Quartz evaluates the expression in Go when every referenced field is included in the update; partial updates are enforced by PostgreSQL and returned as `CodeCheckViolation`.
