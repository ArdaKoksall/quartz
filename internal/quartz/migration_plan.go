package quartz

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

type databaseField struct {
	sqlType    string
	nullable   bool
	identity   string
	primaryKey bool
	unique     bool
	references []string
}

// PlanMigration writes SQL for additive changes against the initialized database.
func PlanMigration(ctx context.Context, name string) (string, error) {
	if !migrationNamePattern.MatchString(name) {
		return "", errors.New("migration name must start with a lowercase letter and use up to 63 lowercase letters, digits or underscores")
	}
	tables, err := readSchema()
	if err != nil {
		return "", err
	}
	conn, err := Connect(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Close(context.Background())

	var path string
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, migrationLock); err != nil {
			return err
		}
		migrations, err := readMigrations()
		if err != nil {
			return err
		}
		applied, err := appliedMigrations(ctx, tx, migrations)
		if err != nil {
			return err
		}
		if applied != len(migrations) {
			return errors.New("apply pending migrations before planning another migration")
		}
		fields, err := readDatabaseFields(ctx, tx, tables)
		if err != nil {
			return err
		}
		sql, err := planAdditions(tables, fields)
		if err != nil || sql == "" {
			return err
		}
		version := migrations[len(migrations)-1].version
		if version == math.MaxInt64 {
			return errors.New("migration version limit reached")
		}
		dir := filepath.Join(migrationsDir, fmt.Sprintf("%d_%s", version+1, name))
		if err := writeMigration(ctx, dir, name, sql); err != nil {
			return err
		}
		path = filepath.Join(dir, migrationSQLFile)
		return nil
	})
	return path, err
}

const databaseFieldsSQL = `
SELECT c.relname, c.relkind::text, COALESCE(a.attname::text, ''),
       COALESCE(pg_catalog.format_type(a.atttypid, a.atttypmod), ''),
       COALESCE(NOT a.attnotnull, false), COALESCE(a.attidentity::text, ''),
       EXISTS (SELECT FROM pg_catalog.pg_index i WHERE i.indrelid = c.oid
               AND i.indkey[0] = a.attnum AND i.indnkeyatts = 1 AND i.indisprimary),
       EXISTS (SELECT FROM pg_catalog.pg_index i WHERE i.indrelid = c.oid
               AND i.indkey[0] = a.attnum AND i.indnkeyatts = 1 AND i.indisunique
               AND i.indisvalid AND i.indimmediate AND i.indpred IS NULL),
       ARRAY(SELECT CASE WHEN ns.nspname = pg_catalog.current_schema()
                         THEN target.relname || '.' || attr.attname
                         ELSE ns.nspname || '.' || target.relname || '.' || attr.attname END
             FROM pg_catalog.pg_constraint key
             JOIN pg_catalog.pg_class target ON target.oid = key.confrelid
             JOIN pg_catalog.pg_namespace ns ON ns.oid = target.relnamespace
             JOIN pg_catalog.pg_attribute attr ON attr.attrelid = target.oid AND attr.attnum = key.confkey[1]
             WHERE key.conrelid = c.oid AND key.contype = 'f' AND key.conkey = ARRAY[a.attnum])
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
WHERE n.nspname = pg_catalog.current_schema() AND c.relname::text = ANY($1)
`

func readDatabaseFields(ctx context.Context, tx pgx.Tx, tables []table) (map[string]map[string]databaseField, error) {
	names := make([]string, 0, len(tables))
	for _, table := range tables {
		names = append(names, table.name)
	}
	rows, err := tx.Query(ctx, databaseFieldsSQL, names)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tablesByName := make(map[string]map[string]databaseField)
	for rows.Next() {
		var tableName, kind, fieldName string
		var field databaseField
		err := rows.Scan(&tableName, &kind, &fieldName, &field.sqlType, &field.nullable, &field.identity,
			&field.primaryKey, &field.unique, &field.references)
		if err != nil {
			return nil, err
		}
		if kind != "r" && kind != "p" {
			return nil, fmt.Errorf("%q already exists and is not a table", tableName)
		}
		if tablesByName[tableName] == nil {
			tablesByName[tableName] = make(map[string]databaseField)
		}
		if fieldName != "" {
			tablesByName[tableName][fieldName] = field
		}
	}
	return tablesByName, rows.Err()
}

func planAdditions(tables []table, database map[string]map[string]databaseField) (string, error) {
	var statements, references []string
	for _, table := range tables {
		existing, tableExists := database[table.name]
		if !tableExists {
			statements = append(statements, table.createSQL(false))
		}
		known := 0
		for _, column := range table.columns {
			if current, exists := existing[column.name]; exists {
				if !current.matches(column) {
					return "", fmt.Errorf("%s.%s differs from the schema: write a SQL migration for changes to existing columns", table.name, column.name)
				}
				known++
				continue
			}
			if tableExists {
				if !column.nullable {
					return "", fmt.Errorf("%s.%s is required: write a SQL migration that supplies values for existing rows", table.name, column.name)
				}
				name := pgx.Identifier{table.name}.Sanitize()
				statements = append(statements, "ALTER TABLE "+name+" ADD COLUMN "+column.definitionSQL())
			}
			if column.reference != nil {
				references = append(references, column.foreignKeySQL(table.name))
			}
		}
		if known != len(existing) {
			return "", fmt.Errorf("%s contains columns missing from the Quartz schema: write a SQL migration for removals and renames", table.name)
		}
	}
	statements = append(statements, references...)
	if len(statements) == 0 {
		return "", nil
	}
	return strings.Join(statements, ";\n") + ";\n", nil
}

func (f databaseField) matches(c column) bool {
	identity := ""
	if c.autoInc {
		identity = "d"
	}
	var references []string
	if c.reference != nil {
		references = []string{c.reference.table + "." + c.reference.field}
	}
	return f.sqlType == c.typ.sql && f.nullable == c.nullable && f.identity == identity &&
		f.primaryKey == c.primaryKey && f.unique == (c.unique || c.primaryKey) &&
		slices.Equal(f.references, references)
}
