package quartz

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

type databaseFK struct {
	constraintName string
	encoded        string // targetTable.targetCol|delCode|updCode (or schema.targetTable.targetCol|...)
}

type databaseField struct {
	sqlType     string
	typeKind    string
	typeName    string
	typeLocal   bool
	nullable    bool
	identity    string
	defaultExpr string
	primaryKey  bool
	unique      bool
	references  []string
	fks         []databaseFK
}

type databaseIndex struct {
	name           string
	constraintName string
	columns        []string
	unique         bool
}

type databaseCheck struct {
	name       string
	definition string
}

type databaseState struct {
	enums   map[string][]string
	tables  map[string]map[string]databaseField
	indexes map[string][]databaseIndex
	checks  map[string][]databaseCheck
}

// PlanOptions configures migration planning.
type PlanOptions struct {
	Name             string
	DryRun           bool
	AllowDestructive bool
}

// PlanMigration writes SQL for additive changes against the initialized database.
func PlanMigration(ctx context.Context, name string) (string, error) {
	return PlanMigrationWithOptions(ctx, PlanOptions{Name: name})
}

// PlanMigrationDryRun returns the SQL that PlanMigration would write without creating files.
func PlanMigrationDryRun(ctx context.Context) (string, error) {
	return PlanMigrationWithOptions(ctx, PlanOptions{DryRun: true})
}

// PlanMigrationWithOptions drafts SQL for schema changes against the initialized database.
func PlanMigrationWithOptions(ctx context.Context, opts PlanOptions) (string, error) {
	if !opts.DryRun && !migrationNamePattern.MatchString(opts.Name) {
		return "", errors.New("migration name must start with a lowercase letter and use up to 63 lowercase letters, digits or underscores")
	}
	doc, err := readSchema()
	if err != nil {
		return "", err
	}
	conn, err := Connect(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Close(context.Background())

	var result string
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
		var state databaseState
		if opts.AllowDestructive {
			state, err = readFullDatabaseState(ctx, tx)
		} else {
			state, err = readDatabaseState(ctx, tx, doc)
		}
		if err != nil {
			return err
		}
		sql, err := planChanges(doc, state, opts.AllowDestructive)
		if err != nil || sql == "" {
			return err
		}
		if opts.DryRun {
			result = sql
			return nil
		}
		version := migrations[len(migrations)-1].version
		if version == math.MaxInt64 {
			return errors.New("migration version limit reached")
		}
		dir := filepath.Join(currentMigrationsDir(), fmt.Sprintf("%d_%s", version+1, opts.Name))
		if err := writeMigration(ctx, dir, opts.Name, sql, ""); err != nil {
			return err
		}
		result = filepath.Join(dir, migrationSQLFile)
		return nil
	})
	return result, err
}

const databaseEnumsSQL = `
SELECT t.typname::text,
       ARRAY(SELECT e.enumlabel::text
             FROM pg_catalog.pg_enum e
             WHERE e.enumtypid = t.oid
             ORDER BY e.enumsortorder)
FROM pg_catalog.pg_type t
JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace
WHERE n.nspname = pg_catalog.current_schema() AND t.typtype = 'e' AND t.typname::text = ANY($1)
`

const allDatabaseEnumsSQL = `
SELECT t.typname::text,
       ARRAY(SELECT e.enumlabel::text
             FROM pg_catalog.pg_enum e
             WHERE e.enumtypid = t.oid
             ORDER BY e.enumsortorder)
FROM pg_catalog.pg_type t
JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace
WHERE n.nspname = pg_catalog.current_schema() AND t.typtype = 'e'
ORDER BY t.typname
`

const databaseFieldsSQL = `
SELECT c.relname, c.relkind::text, COALESCE(a.attname::text, ''),
       COALESCE(pg_catalog.format_type(a.atttypid, a.atttypmod), ''),
       COALESCE(t.typtype::text, ''),
       COALESCE(t.typname::text, ''),
       COALESCE(tn.nspname = pg_catalog.current_schema(), false),
       COALESCE(NOT a.attnotnull, false),
       COALESCE(a.attidentity::text, ''),
       COALESCE(pg_catalog.pg_get_expr(d.adbin, d.adrelid), ''),
       EXISTS (SELECT FROM pg_catalog.pg_index i WHERE i.indrelid = c.oid
               AND i.indkey[0] = a.attnum AND i.indnkeyatts = 1 AND i.indisprimary),
       EXISTS (SELECT FROM pg_catalog.pg_index i WHERE i.indrelid = c.oid
               AND i.indkey[0] = a.attnum AND i.indnkeyatts = 1 AND i.indisunique
               AND i.indisvalid AND i.indimmediate AND i.indpred IS NULL),
       ARRAY(SELECT CASE WHEN ns.nspname = pg_catalog.current_schema()
                         THEN target.relname || '.' || attr.attname
                         ELSE ns.nspname || '.' || target.relname || '.' || attr.attname END
                    || '|' || key.confdeltype::text || '|' || key.confupdtype::text
             FROM pg_catalog.pg_constraint key
             JOIN pg_catalog.pg_class target ON target.oid = key.confrelid
             JOIN pg_catalog.pg_namespace ns ON ns.oid = target.relnamespace
             JOIN pg_catalog.pg_attribute attr ON attr.attrelid = target.oid AND attr.attnum = key.confkey[1]
             WHERE key.conrelid = c.oid AND key.contype = 'f' AND key.conkey = ARRAY[a.attnum]
             ORDER BY 1),
       ARRAY(SELECT key.conname::text
             FROM pg_catalog.pg_constraint key
             JOIN pg_catalog.pg_class target ON target.oid = key.confrelid
             JOIN pg_catalog.pg_namespace ns ON ns.oid = target.relnamespace
             JOIN pg_catalog.pg_attribute attr ON attr.attrelid = target.oid AND attr.attnum = key.confkey[1]
             WHERE key.conrelid = c.oid AND key.contype = 'f' AND key.conkey = ARRAY[a.attnum]
             ORDER BY CASE WHEN ns.nspname = pg_catalog.current_schema()
                           THEN target.relname || '.' || attr.attname
                           ELSE ns.nspname || '.' || target.relname || '.' || attr.attname END
                      || '|' || key.confdeltype::text || '|' || key.confupdtype::text)
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
LEFT JOIN pg_catalog.pg_type t ON t.oid = a.atttypid
LEFT JOIN pg_catalog.pg_namespace tn ON tn.oid = t.typnamespace
LEFT JOIN pg_catalog.pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
WHERE n.nspname = pg_catalog.current_schema() AND c.relname::text = ANY($1)
`

const allDatabaseFieldsSQL = `
SELECT c.relname, c.relkind::text, COALESCE(a.attname::text, ''),
       COALESCE(pg_catalog.format_type(a.atttypid, a.atttypmod), ''),
       COALESCE(t.typtype::text, ''),
       COALESCE(t.typname::text, ''),
       COALESCE(tn.nspname = pg_catalog.current_schema(), false),
       COALESCE(NOT a.attnotnull, false),
       COALESCE(a.attidentity::text, ''),
       COALESCE(pg_catalog.pg_get_expr(d.adbin, d.adrelid), ''),
       EXISTS (SELECT FROM pg_catalog.pg_index i WHERE i.indrelid = c.oid
               AND i.indkey[0] = a.attnum AND i.indnkeyatts = 1 AND i.indisprimary),
       EXISTS (SELECT FROM pg_catalog.pg_index i WHERE i.indrelid = c.oid
               AND i.indkey[0] = a.attnum AND i.indnkeyatts = 1 AND i.indisunique
               AND i.indisvalid AND i.indimmediate AND i.indpred IS NULL),
       ARRAY(SELECT CASE WHEN ns.nspname = pg_catalog.current_schema()
                         THEN target.relname || '.' || attr.attname
                         ELSE ns.nspname || '.' || target.relname || '.' || attr.attname END
                    || '|' || key.confdeltype::text || '|' || key.confupdtype::text
             FROM pg_catalog.pg_constraint key
             JOIN pg_catalog.pg_class target ON target.oid = key.confrelid
             JOIN pg_catalog.pg_namespace ns ON ns.oid = target.relnamespace
             JOIN pg_catalog.pg_attribute attr ON attr.attrelid = target.oid AND attr.attnum = key.confkey[1]
             WHERE key.conrelid = c.oid AND key.contype = 'f' AND key.conkey = ARRAY[a.attnum]
             ORDER BY 1),
       ARRAY(SELECT key.conname::text
             FROM pg_catalog.pg_constraint key
             JOIN pg_catalog.pg_class target ON target.oid = key.confrelid
             JOIN pg_catalog.pg_namespace ns ON ns.oid = target.relnamespace
             JOIN pg_catalog.pg_attribute attr ON attr.attrelid = target.oid AND attr.attnum = key.confkey[1]
             WHERE key.conrelid = c.oid AND key.contype = 'f' AND key.conkey = ARRAY[a.attnum]
             ORDER BY CASE WHEN ns.nspname = pg_catalog.current_schema()
                           THEN target.relname || '.' || attr.attname
                           ELSE ns.nspname || '.' || target.relname || '.' || attr.attname END
                      || '|' || key.confdeltype::text || '|' || key.confupdtype::text)
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
LEFT JOIN pg_catalog.pg_type t ON t.oid = a.atttypid
LEFT JOIN pg_catalog.pg_namespace tn ON tn.oid = t.typnamespace
LEFT JOIN pg_catalog.pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
WHERE n.nspname = pg_catalog.current_schema() AND c.relkind IN ('r', 'p')
ORDER BY c.relname, a.attnum
`

const databaseIndexesSQL = `
SELECT c.relname::text,
       idx.relname::text,
       COALESCE(con.conname::text, ''),
       i.indisunique,
       ARRAY(SELECT a.attname::text
             FROM unnest(i.indkey) WITH ORDINALITY AS k(attnum, ord)
             JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attnum = k.attnum
             WHERE k.ord <= i.indnkeyatts
             ORDER BY k.ord)
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_index i ON i.indrelid = c.oid
JOIN pg_catalog.pg_class idx ON idx.oid = i.indexrelid
LEFT JOIN pg_catalog.pg_constraint con ON con.conindid = i.indexrelid AND con.contype = 'u'
WHERE n.nspname = pg_catalog.current_schema()
  AND c.relname::text = ANY($1)
  AND i.indisvalid
  AND NOT i.indisprimary
  AND i.indpred IS NULL
  AND i.indexprs IS NULL
`

const allDatabaseIndexesSQL = `
SELECT c.relname::text,
       idx.relname::text,
       COALESCE(con.conname::text, ''),
       i.indisunique,
       ARRAY(SELECT a.attname::text
             FROM unnest(i.indkey) WITH ORDINALITY AS k(attnum, ord)
             JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attnum = k.attnum
             WHERE k.ord <= i.indnkeyatts
             ORDER BY k.ord)
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_index i ON i.indrelid = c.oid
JOIN pg_catalog.pg_class idx ON idx.oid = i.indexrelid
LEFT JOIN pg_catalog.pg_constraint con ON con.conindid = i.indexrelid AND con.contype = 'u'
WHERE n.nspname = pg_catalog.current_schema()
  AND c.relkind IN ('r', 'p')
  AND i.indisvalid
  AND NOT i.indisprimary
  AND i.indpred IS NULL
  AND i.indexprs IS NULL
ORDER BY c.relname, idx.relname
`

const databaseChecksSQL = `
SELECT c.relname::text,
       con.conname::text,
       pg_catalog.pg_get_constraintdef(con.oid)
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_constraint con ON con.conrelid = c.oid
WHERE n.nspname = pg_catalog.current_schema()
  AND c.relname::text = ANY($1)
  AND con.contype = 'c'
ORDER BY c.relname, con.conname
`

const allDatabaseChecksSQL = `
SELECT c.relname::text,
       con.conname::text,
       pg_catalog.pg_get_constraintdef(con.oid)
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_constraint con ON con.conrelid = c.oid
WHERE n.nspname = pg_catalog.current_schema()
  AND c.relkind IN ('r', 'p')
  AND con.contype = 'c'
ORDER BY c.relname, con.conname
`

func readDatabaseState(ctx context.Context, tx pgx.Tx, doc schemaDoc) (databaseState, error) {
	enumNames := make([]string, 0, len(doc.enums))
	for _, e := range doc.enums {
		enumNames = append(enumNames, e.name)
	}
	tableNames := make([]string, 0, len(doc.tables))
	for _, t := range doc.tables {
		tableNames = append(tableNames, t.name)
	}
	return readDatabaseStateFiltered(ctx, tx, false, enumNames, tableNames)
}

func readFullDatabaseState(ctx context.Context, tx pgx.Tx) (databaseState, error) {
	return readDatabaseStateFiltered(ctx, tx, true, nil, nil)
}

func readDatabaseStateFiltered(ctx context.Context, tx pgx.Tx, full bool, enumNames, tableNames []string) (databaseState, error) {
	state := databaseState{
		enums:   make(map[string][]string),
		tables:  make(map[string]map[string]databaseField),
		indexes: make(map[string][]databaseIndex),
		checks:  make(map[string][]databaseCheck),
	}

	if full || len(enumNames) > 0 {
		var rows pgx.Rows
		var err error
		if full {
			rows, err = tx.Query(ctx, allDatabaseEnumsSQL)
		} else {
			rows, err = tx.Query(ctx, databaseEnumsSQL, enumNames)
		}
		if err != nil {
			return state, err
		}
		for rows.Next() {
			var name string
			var values []string
			if err := rows.Scan(&name, &values); err != nil {
				rows.Close()
				return state, err
			}
			state.enums[name] = values
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return state, err
		}
		rows.Close()
	}

	if !full && len(tableNames) == 0 {
		return state, nil
	}

	var rows pgx.Rows
	var err error
	if full {
		rows, err = tx.Query(ctx, allDatabaseFieldsSQL)
	} else {
		rows, err = tx.Query(ctx, databaseFieldsSQL, tableNames)
	}
	if err != nil {
		return state, err
	}
	for rows.Next() {
		var tableName, kind, fieldName string
		var field databaseField
		var fkNames []string
		err := rows.Scan(&tableName, &kind, &fieldName, &field.sqlType, &field.typeKind, &field.typeName, &field.typeLocal,
			&field.nullable, &field.identity, &field.defaultExpr, &field.primaryKey, &field.unique, &field.references, &fkNames)
		if err != nil {
			rows.Close()
			return state, err
		}
		if kind != "r" && kind != "p" {
			rows.Close()
			return state, fmt.Errorf("%q already exists and is not a table", tableName)
		}
		for i, encoded := range field.references {
			var conName string
			if i < len(fkNames) {
				conName = fkNames[i]
			}
			field.fks = append(field.fks, databaseFK{constraintName: conName, encoded: encoded})
		}
		if state.tables[tableName] == nil {
			state.tables[tableName] = make(map[string]databaseField)
		}
		if fieldName != "" {
			state.tables[tableName][fieldName] = field
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return state, err
	}
	rows.Close()

	var idxRows pgx.Rows
	if full {
		idxRows, err = tx.Query(ctx, allDatabaseIndexesSQL)
	} else {
		idxRows, err = tx.Query(ctx, databaseIndexesSQL, tableNames)
	}
	if err != nil {
		return state, err
	}
	for idxRows.Next() {
		var tableName string
		var idx databaseIndex
		if err := idxRows.Scan(&tableName, &idx.name, &idx.constraintName, &idx.unique, &idx.columns); err != nil {
			idxRows.Close()
			return state, err
		}
		state.indexes[tableName] = append(state.indexes[tableName], idx)
	}
	if err := idxRows.Err(); err != nil {
		idxRows.Close()
		return state, err
	}
	idxRows.Close()

	var chkRows pgx.Rows
	if full {
		chkRows, err = tx.Query(ctx, allDatabaseChecksSQL)
	} else {
		chkRows, err = tx.Query(ctx, databaseChecksSQL, tableNames)
	}
	if err != nil {
		return state, err
	}
	for chkRows.Next() {
		var tableName string
		var chk databaseCheck
		if err := chkRows.Scan(&tableName, &chk.name, &chk.definition); err != nil {
			chkRows.Close()
			return state, err
		}
		state.checks[tableName] = append(state.checks[tableName], chk)
	}
	if err := chkRows.Err(); err != nil {
		chkRows.Close()
		return state, err
	}
	chkRows.Close()

	return state, nil
}

func planAdditions(doc schemaDoc, state databaseState) (string, error) {
	return planChanges(doc, state, false)
}

func planChanges(doc schemaDoc, state databaseState, allowDestructive bool) (string, error) {
	var (
		enumStatements  []string
		preDrops        []string
		statements      []string
		dropColumns     []string
		dropTables      []string
		dropEnums       []string
		references      []string
		dropChecks      []string
		addChecks       []string
		indexStatements []string
		hasDestructive  bool
	)

	// Track newly added values on existing enums so we can reject unsafe same-tx usage (SQLSTATE 55P04).
	addedEnumValues := make(map[string]map[string]bool)

	declaredEnums := make(map[string]bool, len(doc.enums))
	for _, e := range doc.enums {
		declaredEnums[e.name] = true
		existingVals, exists := state.enums[e.name]
		if !exists {
			enumStatements = append(enumStatements, e.createSQL())
			continue
		}
		for _, oldVal := range existingVals {
			if !slices.Contains(e.values, oldVal) {
				return "", fmt.Errorf("enum %s removed value %q: PostgreSQL does not support dropping enum values in place; write a custom SQL migration", e.name, oldVal)
			}
		}
		for _, val := range e.values {
			if !slices.Contains(existingVals, val) {
				enumStatements = append(enumStatements, fmt.Sprintf("ALTER TYPE %s ADD VALUE IF NOT EXISTS %s",
					pgx.Identifier{e.name}.Sanitize(), quoteSQLString(val)))
				if addedEnumValues[e.name] == nil {
					addedEnumValues[e.name] = make(map[string]bool)
				}
				addedEnumValues[e.name][val] = true
			}
		}
	}

	declaredTables := make(map[string]bool, len(doc.tables))
	for _, t := range doc.tables {
		declaredTables[t.name] = true
		existing, tableExists := state.tables[t.name]
		if !tableExists {
			if err := checkUnsafeNewEnumUsageInTable(t, addedEnumValues); err != nil {
				return "", err
			}
			statements = append(statements, t.createSQL(false))
		}
		known := 0
		declaredCols := make(map[string]bool, len(t.columns))
		for _, col := range t.columns {
			declaredCols[col.name] = true
			if current, exists := existing[col.name]; exists {
				if reason := current.mismatchReason(col, t.isSingleColUnique(col.name)); reason != "" {
					if !allowDestructive {
						return "", fmt.Errorf("%s.%s differs from the schema (%s): write a SQL migration (or pass --allow-destructive)", t.name, col.name, reason)
					}
					if err := checkUnsafeNewEnumUsageInColumn(t.name, col, addedEnumValues); err != nil {
						return "", err
					}
					pDrops, colAlters, colRefs, destructive, err := planColumnAlter(t, col, current, state.indexes[t.name])
					if err != nil {
						return "", err
					}
					preDrops = append(preDrops, pDrops...)
					statements = append(statements, colAlters...)
					references = append(references, colRefs...)
					hasDestructive = hasDestructive || destructive
				}
				known++
				continue
			}
			if tableExists {
				if !col.nullable && !col.hasDefault() {
					return "", fmt.Errorf("%s.%s is required without a @default: write a SQL migration that supplies values for existing rows", t.name, col.name)
				}
				if err := checkUnsafeNewEnumUsageInColumn(t.name, col, addedEnumValues); err != nil {
					return "", err
				}
				name := pgx.Identifier{t.name}.Sanitize()
				statements = append(statements, "ALTER TABLE "+name+" ADD COLUMN "+col.definitionSQL())
			}
			if col.reference != nil {
				references = append(references, col.foreignKeySQL(t.name))
			}
		}
		if known != len(existing) {
			if !allowDestructive {
				return "", fmt.Errorf("%s contains columns missing from the Quartz schema: write a SQL migration for removals and renames (or pass --allow-destructive)", t.name)
			}
			var extraCols []string
			for colName := range existing {
				if !declaredCols[colName] {
					extraCols = append(extraCols, colName)
				}
			}
			slices.Sort(extraCols)
			for _, colName := range extraCols {
				dropColumns = append(dropColumns, fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s",
					pgx.Identifier{t.name}.Sanitize(), pgx.Identifier{colName}.Sanitize()))
				hasDestructive = true
			}
		}

		// Plan CHECK constraint additions, updates, and removals for existing tables.
		if tableExists {
			if err := checkUnsafeNewEnumUsageInTableChecks(t, addedEnumValues); err != nil {
				return "", err
			}
			drops, adds := planTableCheckChanges(t, state.checks[t.name])
			dropChecks = append(dropChecks, drops...)
			addChecks = append(addChecks, adds...)
		}

		// Plan indexes and composite unique constraints.
		existingIdxs := state.indexes[t.name]
		desiredIdxs := t.allIndexes()
		for _, idx := range desiredIdxs {
			if !tableExists {
				if !idx.unique {
					indexStatements = append(indexStatements, createIndexSQL(t.name, idx, false))
				}
				continue
			}
			if hasMatchingIndex(existingIdxs, idx) {
				continue
			}
			if idx.unique {
				cols := make([]string, len(idx.columns))
				for i, c := range idx.columns {
					cols[i] = pgx.Identifier{c}.Sanitize()
				}
				indexStatements = append(indexStatements, fmt.Sprintf("ALTER TABLE %s ADD UNIQUE (%s)",
					pgx.Identifier{t.name}.Sanitize(), strings.Join(cols, ", ")))
			} else {
				indexStatements = append(indexStatements, createIndexSQL(t.name, idx, false))
			}
		}
		if tableExists && allowDestructive {
			for _, cur := range existingIdxs {
				if isIndexDesired(t, desiredIdxs, cur) {
					continue
				}
				// Skip single-column unique indexes already handled by planColumnAlter.
				if cur.unique && len(cur.columns) == 1 {
					continue
				}
				if cur.constraintName != "" {
					preDrops = append(preDrops, fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT %s",
						pgx.Identifier{t.name}.Sanitize(), pgx.Identifier{cur.constraintName}.Sanitize()))
				} else if cur.name != "" {
					preDrops = append(preDrops, fmt.Sprintf("DROP INDEX %s", pgx.Identifier{cur.name}.Sanitize()))
				}
			}
		}
	}

	if allowDestructive {
		var extraTables []string
		for tblName := range state.tables {
			if !declaredTables[tblName] {
				extraTables = append(extraTables, tblName)
			}
		}
		slices.Sort(extraTables)
		for _, tblName := range extraTables {
			dropTables = append(dropTables, fmt.Sprintf("DROP TABLE %s CASCADE", pgx.Identifier{tblName}.Sanitize()))
			hasDestructive = true
		}

		var extraEnums []string
		for enumName := range state.enums {
			if !declaredEnums[enumName] {
				extraEnums = append(extraEnums, enumName)
			}
		}
		slices.Sort(extraEnums)
		for _, enumName := range extraEnums {
			dropEnums = append(dropEnums, fmt.Sprintf("DROP TYPE %s", pgx.Identifier{enumName}.Sanitize()))
			hasDestructive = true
		}
	}

	var all []string
	all = append(all, enumStatements...)
	all = append(all, preDrops...)
	all = append(all, dropChecks...)
	all = append(all, statements...)
	all = append(all, dropColumns...)
	all = append(all, dropTables...)
	all = append(all, dropEnums...)
	all = append(all, references...)
	all = append(all, addChecks...)
	all = append(all, indexStatements...)
	if len(all) == 0 {
		return "", nil
	}
	var prefix string
	if hasDestructive {
		prefix = "-- WARNING: This migration contains destructive changes (DROP / TYPE change).\n-- Review carefully and back up data before applying.\n"
	}
	return prefix + strings.Join(all, ";\n") + ";\n", nil
}

func checkUnsafeNewEnumUsageInColumn(tableName string, col column, addedEnumValues map[string]map[string]bool) error {
	if !col.typ.isEnum || col.defaultVal == nil || col.defaultVal.kind != defaultEnum {
		return nil
	}
	if addedEnumValues[col.typ.name][col.defaultVal.value] {
		return fmt.Errorf("enum %s adds %q and %s.%s uses it as @default in the same migration: PostgreSQL requires committing ALTER TYPE ADD VALUE before using the new value; plan and apply the enum addition first, then add the @default",
			col.typ.name, col.defaultVal.value, tableName, col.name)
	}
	return nil
}

func checkUnsafeNewEnumUsageInTable(t table, addedEnumValues map[string]map[string]bool) error {
	if len(addedEnumValues) == 0 {
		return nil
	}
	for _, col := range t.columns {
		if err := checkUnsafeNewEnumUsageInColumn(t.name, col, addedEnumValues); err != nil {
			return err
		}
	}
	return checkUnsafeNewEnumUsageInTableChecks(t, addedEnumValues)
}

func checkUnsafeNewEnumUsageInTableChecks(t table, addedEnumValues map[string]map[string]bool) error {
	if len(addedEnumValues) == 0 {
		return nil
	}
	colMap := make(map[string]column, len(t.columns))
	for _, c := range t.columns {
		colMap[c.name] = c
	}
	for _, chk := range t.checks {
		if enumName, val, found := findUsedEnumValueInCheck(chk.expr, colMap, addedEnumValues); found {
			return fmt.Errorf("enum %s adds %q and table %s @@check uses it in the same migration: PostgreSQL requires committing ALTER TYPE ADD VALUE before using the new value; plan and apply the enum addition first, then add the @@check",
				enumName, val, t.name)
		}
	}
	return nil
}

func findUsedEnumValueInCheck(expr checkExpr, cols map[string]column, added map[string]map[string]bool) (string, string, bool) {
	switch e := expr.(type) {
	case checkLogicExpr:
		if en, v, ok := findUsedEnumValueInCheck(e.left, cols, added); ok {
			return en, v, true
		}
		return findUsedEnumValueInCheck(e.right, cols, added)
	case checkCompareExpr:
		if e.left.kind == operandField && e.right.kind == operandEnum {
			if col, ok := cols[e.left.value]; ok && col.typ.isEnum && added[col.typ.name][e.right.value] {
				return col.typ.name, e.right.value, true
			}
		}
		if e.right.kind == operandField && e.left.kind == operandEnum {
			if col, ok := cols[e.right.value]; ok && col.typ.isEnum && added[col.typ.name][e.left.value] {
				return col.typ.name, e.left.value, true
			}
		}
	}
	return "", "", false
}

func isIndexDesired(t table, desired []tableIndex, cur databaseIndex) bool {
	if cur.unique && len(cur.columns) == 1 {
		for _, c := range t.columns {
			if c.name == cur.columns[0] && (c.unique || c.primaryKey) {
				return true
			}
		}
	}
	for _, d := range desired {
		if d.unique == cur.unique && slices.Equal(d.columns, cur.columns) {
			return true
		}
	}
	return false
}

func planColumnAlter(t table, col column, cur databaseField, tableIndexes []databaseIndex) (preDrops, alters, refs []string, destructive bool, err error) {
	tbl := pgx.Identifier{t.name}.Sanitize()
	colID := pgx.Identifier{col.name}.Sanitize()

	if cur.primaryKey != col.primaryKey {
		return nil, nil, nil, false, fmt.Errorf("%s.%s primary key change requires a custom SQL migration", t.name, col.name)
	}

	// 1. Default / identity drop before type change if needed.
	typeChanged := !cur.matchesType(col)
	defaultChanged := !cur.matchesDefault(col)
	if typeChanged || defaultChanged {
		if cur.identity != "" && !col.autoInc {
			alters = append(alters, fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s DROP IDENTITY IF EXISTS", tbl, colID))
		} else if cur.defaultExpr != "" && (!col.hasDefault() || typeChanged || col.autoInc) {
			alters = append(alters, fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s DROP DEFAULT", tbl, colID))
		}
	}

	// 2. Type change.
	if typeChanged {
		alters = append(alters, fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s TYPE %s USING %s::%s",
			tbl, colID, col.typ.sql, colID, col.typ.sql))
		destructive = true
	}

	// 3. Nullability change.
	if cur.nullable != col.nullable {
		if col.nullable {
			alters = append(alters, fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s DROP NOT NULL", tbl, colID))
		} else {
			alters = append(alters, fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s SET NOT NULL", tbl, colID))
		}
	}

	// 4. Default / identity set.
	if typeChanged || defaultChanged {
		if col.autoInc && cur.identity == "" && !strings.HasPrefix(strings.TrimSpace(cur.defaultExpr), "nextval(") {
			alters = append(alters, fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s ADD GENERATED BY DEFAULT AS IDENTITY", tbl, colID))
		} else if col.defaultVal != nil {
			alters = append(alters, fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s SET DEFAULT %s", tbl, colID, col.defaultVal.sql()))
		}
	}

	// 5. Unique constraint change (single-column).
	wantUnique := col.unique || col.primaryKey || t.isSingleColUnique(col.name)
	if cur.unique != wantUnique {
		if wantUnique && !t.isSingleColUnique(col.name) {
			alters = append(alters, fmt.Sprintf("ALTER TABLE %s ADD UNIQUE (%s)", tbl, colID))
		} else if !wantUnique {
			for _, idx := range tableIndexes {
				if idx.unique && len(idx.columns) == 1 && idx.columns[0] == col.name {
					if idx.constraintName != "" {
						preDrops = append(preDrops, fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT %s", tbl, pgx.Identifier{idx.constraintName}.Sanitize()))
					} else if idx.name != "" {
						preDrops = append(preDrops, fmt.Sprintf("DROP INDEX %s", pgx.Identifier{idx.name}.Sanitize()))
					}
				}
			}
		}
	}

	// 6. Foreign key change.
	var expectedRefs []string
	if col.reference != nil {
		expectedRefs = []string{fmt.Sprintf("%s.%s|%s|%s",
			col.reference.table, col.reference.field,
			pgActionCode(col.reference.onDelete), pgActionCode(col.reference.onUpdate))}
	}
	if !slices.Equal(cur.references, expectedRefs) {
		for _, fk := range cur.fks {
			if fk.constraintName != "" {
				preDrops = append(preDrops, fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT %s", tbl, pgx.Identifier{fk.constraintName}.Sanitize()))
			}
		}
		if col.reference != nil {
			refs = append(refs, col.foreignKeySQL(t.name))
		}
	}

	return preDrops, alters, refs, destructive, nil
}

func planTableCheckChanges(t table, existing []databaseCheck) (drops, adds []string) {
	desired := t.allChecks()
	existingByName := make(map[string]databaseCheck, len(existing))
	for _, chk := range existing {
		existingByName[chk.name] = chk
	}
	handledExisting := make(map[string]bool, len(existing))

	for _, want := range desired {
		wantNorm := normalizeCheckSQL(want.exprSQL)
		if cur, ok := existingByName[want.name]; ok {
			handledExisting[cur.name] = true
			if normalizeCheckSQL(cur.definition) != wantNorm {
				drops = append(drops, dropCheckSQL(t.name, cur.name))
				adds = append(adds, want.addSQL(t.name))
			}
			continue
		}
		// If an unmatched existing constraint already enforces the exact same rule (e.g. after introspect), keep it.
		matchedByExpr := false
		for _, cur := range existing {
			if handledExisting[cur.name] {
				continue
			}
			if normalizeCheckSQL(cur.definition) == wantNorm {
				handledExisting[cur.name] = true
				matchedByExpr = true
				break
			}
		}
		if !matchedByExpr {
			adds = append(adds, want.addSQL(t.name))
		}
	}

	// Automatically drop only Quartz-managed CHECK constraints removed from the schema.
	for _, cur := range existing {
		if handledExisting[cur.name] {
			continue
		}
		if isQuartzManagedCheck(t.name, cur.name) {
			drops = append(drops, dropCheckSQL(t.name, cur.name))
		}
	}
	return drops, adds
}

func hasMatchingIndex(existing []databaseIndex, target tableIndex) bool {
	for _, idx := range existing {
		if idx.unique == target.unique && slices.Equal(idx.columns, target.columns) {
			return true
		}
	}
	return false
}

func pgActionCode(action string) string {
	switch action {
	case "CASCADE":
		return "c"
	case "SET NULL":
		return "n"
	case "RESTRICT":
		return "r"
	default:
		return "a"
	}
}

func (f databaseField) matchesType(c column) bool {
	if c.typ.isEnum {
		return f.typeKind == "e" && f.typeLocal && f.typeName == c.typ.name
	}
	return f.sqlType == c.typ.sql
}

func (f databaseField) matchesDefault(c column) bool {
	if c.autoInc {
		return f.identity == "d" || f.identity == "a" || strings.HasPrefix(strings.TrimSpace(f.defaultExpr), "nextval(")
	}
	if f.identity != "" {
		return false
	}
	if c.defaultVal == nil {
		return f.defaultExpr == ""
	}
	if f.defaultExpr == "" {
		return false
	}
	expr := strings.TrimSpace(f.defaultExpr)
	switch c.defaultVal.kind {
	case defaultNow:
		return expr == "now()" || expr == "CURRENT_TIMESTAMP"
	case defaultUUID:
		return expr == "gen_random_uuid()"
	case defaultBool:
		return expr == c.defaultVal.value
	case defaultInt:
		return normalizePGNumericDefault(expr) == c.defaultVal.value
	case defaultFloat:
		got, err1 := strconv.ParseFloat(normalizePGNumericDefault(expr), 64)
		want, err2 := strconv.ParseFloat(c.defaultVal.value, 64)
		return err1 == nil && err2 == nil && got == want
	case defaultString:
		switch c.typ.name {
		case "Json":
			return jsonEqual(normalizePGStringDefault(expr), c.defaultVal.value)
		case "UUID":
			return strings.EqualFold(normalizePGStringDefault(expr), c.defaultVal.value)
		case "Decimal":
			gotRat, ok1 := parseRat(normalizePGNumericDefault(expr))
			wantRat, ok2 := parseRat(c.defaultVal.value)
			if ok1 && ok2 {
				return gotRat.Cmp(wantRat) == 0
			}
			return normalizePGStringDefault(expr) == c.defaultVal.value
		default:
			return normalizePGStringDefault(expr) == c.defaultVal.value
		}
	case defaultEnum:
		return normalizePGStringDefault(expr) == c.defaultVal.value
	default:
		return false
	}
}

func jsonEqual(a, b string) bool {
	var va, vb any
	if err := json.Unmarshal([]byte(a), &va); err != nil {
		return false
	}
	if err := json.Unmarshal([]byte(b), &vb); err != nil {
		return false
	}
	return reflect.DeepEqual(va, vb)
}

func normalizePGNumericDefault(expr string) string {
	s := strings.TrimSpace(expr)
	for {
		prev := s
		s = stripOuterParens(s)
		s = stripPGTypeCast(s)
		s = stripOuterParens(s)
		if s == prev {
			break
		}
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		s = strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	return strings.TrimSpace(s)
}

func normalizePGStringDefault(expr string) string {
	s := strings.TrimSpace(expr)
	for {
		prev := s
		s = stripOuterParens(s)
		s = stripPGTypeCast(s)
		s = stripOuterParens(s)
		if s == prev {
			break
		}
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	return s
}

func stripPGTypeCast(expr string) string {
	// Remove trailing ::type cast outside of single-quoted string literals and parentheses.
	inQuote := false
	depth := 0
	for i := 0; i < len(expr); i++ {
		if expr[i] == '\'' {
			if inQuote && i+1 < len(expr) && expr[i+1] == '\'' {
				i++
				continue
			}
			inQuote = !inQuote
		} else if !inQuote {
			if expr[i] == '(' {
				depth++
			} else if expr[i] == ')' && depth > 0 {
				depth--
			} else if depth == 0 && expr[i] == ':' && i+1 < len(expr) && expr[i+1] == ':' {
				return strings.TrimSpace(expr[:i])
			}
		}
	}
	return strings.TrimSpace(expr)
}

func (f databaseField) mismatchReason(c column, singleColTableUnique bool) string {
	if !f.matchesType(c) {
		return fmt.Sprintf("database type %q vs schema type %s", f.sqlType, c.typ.name)
	}
	if f.nullable != c.nullable {
		return "nullability changed"
	}
	if !f.matchesDefault(c) {
		return "default or identity changed"
	}
	if f.primaryKey != c.primaryKey {
		return "primary key changed"
	}
	if c.unique || c.primaryKey {
		if !f.unique {
			return "unique constraint changed"
		}
	} else if !singleColTableUnique && f.unique {
		return "unique constraint changed"
	}
	var expectedRefs []string
	if c.reference != nil {
		expectedRefs = []string{fmt.Sprintf("%s.%s|%s|%s",
			c.reference.table, c.reference.field,
			pgActionCode(c.reference.onDelete), pgActionCode(c.reference.onUpdate))}
	}
	if !slices.Equal(f.references, expectedRefs) {
		return "foreign key changed"
	}
	return ""
}

// sortStrings returns a sorted copy of keys for deterministic output.
func sortStrings(in []string) []string {
	out := append([]string(nil), in...)
	slices.SortFunc(out, cmp.Compare)
	return out
}
