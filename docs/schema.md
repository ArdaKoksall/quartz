# Schema reference

`quartz/schema.quartz` declares PostgreSQL tables. A table contains fields written as `Type fieldName`. Add attributes after a colon and separate them with whitespace. Identifiers preserve case in PostgreSQL. Quartz accepts letters, digits after the first character, and underscores. PostgreSQL limits table and field identifiers to 63 bytes.

| Quartz | PostgreSQL | Generated Go |
| --- | --- | --- |
| `Int` | `integer` | `int32` |
| `String` | `text` | `string` |
| `Boolean` | `boolean` | `bool` |
| `Float` | `double precision` | `float64` |
| `DateTime` | `timestamp with time zone` | `time.Time` |

Fields are required by default. Write `String? nickname` for a nullable string. Nullable model and create fields use pointers. Use `quartzgen.Set(&value)` to update a nullable field and `quartzgen.Set[*string](nil)` to clear a nullable string. A nullable field filter uses the same constructors. Leaving the update or filter field at its zero value omits it.

| Attribute | Effect |
| --- | --- |
| `@id` | Marks the table's primary key. Use one non-nullable field per table. |
| `@unique` | Adds a single-column unique constraint. A generated selector takes a non-null value. |
| `@default(autoinc())` | Adds an identity default to a non-nullable `Int`. Omit the identity field in a create input to let PostgreSQL set it. |
| `@references(User.id)` | Adds a foreign key to an `@id` or `@unique` field of the same type. The referenced table can appear later in the file. The relationship uses PostgreSQL's default update and delete behavior. |

Use `//` for a line comment and `/* … */` for a block comment. `quartz validate` checks names and attributes before migration or client generation.

The client represents foreign keys as typed scalar fields. Use those fields as equality filters to fetch related records. For a multi-step operation in one transaction, pass the same pgx transaction to the generated client.
