package quartz

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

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
}

type databaseIndex struct {
	columns []string
	unique  bool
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

// PlanMigration writes SQL for additive changes against the initialized database.
func PlanMigration(ctx context.Context, name string) (string, error) {
	return planMigration(ctx, name, false)
}

// PlanMigrationDryRun returns the SQL that PlanMigration would write without creating files.
func PlanMigrationDryRun(ctx context.Context) (string, error) {
	return planMigration(ctx, "", true)
}

func planMigration(ctx context.Context, name string, dryRun bool) (string, error) {
	if !dryRun && !migrationNamePattern.MatchString(name) {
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
		state, err := readDatabaseState(ctx, tx, doc)
		if err != nil {
			return err
		}
		sql, err := planAdditions(doc, state)
		if err != nil || sql == "" {
			return err
		}
		if dryRun {
			result = sql
			return nil
		}
		version := migrations[len(migrations)-1].version
		if version == math.MaxInt64 {
			return errors.New("migration version limit reached")
		}
		dir := filepath.Join(migrationsDir, fmt.Sprintf("%d_%s", version+1, name))
		if err := writeMigration(ctx, dir, name, sql); err != nil {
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
             ORDER BY 1)
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
LEFT JOIN pg_catalog.pg_type t ON t.oid = a.atttypid
LEFT JOIN pg_catalog.pg_namespace tn ON tn.oid = t.typnamespace
LEFT JOIN pg_catalog.pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
WHERE n.nspname = pg_catalog.current_schema() AND c.relname::text = ANY($1)
`

const databaseIndexesSQL = `
SELECT c.relname::text,
       i.indisunique,
       ARRAY(SELECT a.attname::text
             FROM unnest(i.indkey) WITH ORDINALITY AS k(attnum, ord)
             JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attnum = k.attnum
             WHERE k.ord <= i.indnkeyatts
             ORDER BY k.ord)
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_index i ON i.indrelid = c.oid
WHERE n.nspname = pg_catalog.current_schema()
  AND c.relname::text = ANY($1)
  AND i.indisvalid
  AND NOT i.indisprimary
  AND i.indpred IS NULL
  AND i.indexprs IS NULL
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

func readDatabaseState(ctx context.Context, tx pgx.Tx, doc schemaDoc) (databaseState, error) {
	state := databaseState{
		enums:   make(map[string][]string),
		tables:  make(map[string]map[string]databaseField),
		indexes: make(map[string][]databaseIndex),
		checks:  make(map[string][]databaseCheck),
	}

	if len(doc.enums) > 0 {
		enumNames := make([]string, 0, len(doc.enums))
		for _, e := range doc.enums {
			enumNames = append(enumNames, e.name)
		}
		rows, err := tx.Query(ctx, databaseEnumsSQL, enumNames)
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

	tableNames := make([]string, 0, len(doc.tables))
	for _, t := range doc.tables {
		tableNames = append(tableNames, t.name)
	}
	if len(tableNames) == 0 {
		return state, nil
	}

	rows, err := tx.Query(ctx, databaseFieldsSQL, tableNames)
	if err != nil {
		return state, err
	}
	for rows.Next() {
		var tableName, kind, fieldName string
		var field databaseField
		err := rows.Scan(&tableName, &kind, &fieldName, &field.sqlType, &field.typeKind, &field.typeName, &field.typeLocal,
			&field.nullable, &field.identity, &field.defaultExpr, &field.primaryKey, &field.unique, &field.references)
		if err != nil {
			rows.Close()
			return state, err
		}
		if kind != "r" && kind != "p" {
			rows.Close()
			return state, fmt.Errorf("%q already exists and is not a table", tableName)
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

	idxRows, err := tx.Query(ctx, databaseIndexesSQL, tableNames)
	if err != nil {
		return state, err
	}
	for idxRows.Next() {
		var tableName string
		var idx databaseIndex
		if err := idxRows.Scan(&tableName, &idx.unique, &idx.columns); err != nil {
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

	chkRows, err := tx.Query(ctx, databaseChecksSQL, tableNames)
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
	var statements, references, dropChecks, addChecks, indexStatements []string

	// Plan enum additions.
	for _, e := range doc.enums {
		existingVals, exists := state.enums[e.name]
		if !exists {
			statements = append(statements, e.createSQL())
			continue
		}
		for _, oldVal := range existingVals {
			if !slices.Contains(e.values, oldVal) {
				return "", fmt.Errorf("enum %s removed value %q: write a SQL migration for enum value removals", e.name, oldVal)
			}
		}
		for _, val := range e.values {
			if !slices.Contains(existingVals, val) {
				statements = append(statements, fmt.Sprintf("ALTER TYPE %s ADD VALUE IF NOT EXISTS %s",
					pgx.Identifier{e.name}.Sanitize(), quoteSQLString(val)))
			}
		}
	}

	// Plan table, column, FK, and index additions.
	for _, t := range doc.tables {
		existing, tableExists := state.tables[t.name]
		if !tableExists {
			statements = append(statements, t.createSQL(false))
		}
		known := 0
		for _, col := range t.columns {
			if current, exists := existing[col.name]; exists {
				if reason := current.mismatchReason(col); reason != "" {
					return "", fmt.Errorf("%s.%s differs from the schema (%s): write a SQL migration for changes to existing columns", t.name, col.name, reason)
				}
				known++
				continue
			}
			if tableExists {
				if !col.nullable && !col.hasDefault() {
					return "", fmt.Errorf("%s.%s is required without a @default: write a SQL migration that supplies values for existing rows", t.name, col.name)
				}
				name := pgx.Identifier{t.name}.Sanitize()
				statements = append(statements, "ALTER TABLE "+name+" ADD COLUMN "+col.definitionSQL())
			}
			if col.reference != nil {
				references = append(references, col.foreignKeySQL(t.name))
			}
		}
		if known != len(existing) {
			return "", fmt.Errorf("%s contains columns missing from the Quartz schema: write a SQL migration for removals and renames", t.name)
		}

		// Plan CHECK constraint additions, updates, and removals for existing tables.
		if tableExists {
			drops, adds := planTableCheckChanges(t, state.checks[t.name])
			dropChecks = append(dropChecks, drops...)
			addChecks = append(addChecks, adds...)
		}

		// Plan indexes and composite unique constraints.
		existingIdxs := state.indexes[t.name]
		for _, idx := range t.allIndexes() {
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
	}

	statements = append(statements, references...)
	statements = append(statements, dropChecks...)
	statements = append(statements, addChecks...)
	statements = append(statements, indexStatements...)
	if len(statements) == 0 {
		return "", nil
	}
	return strings.Join(statements, ";\n") + ";\n", nil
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

	// Automatically drop Quartz-managed CHECK constraints removed from the schema.
	for _, cur := range existing {
		if handledExisting[cur.name] {
			continue
		}
		if strings.HasPrefix(cur.name, "chk_") {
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
		return f.identity == "d"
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
	case defaultString, defaultEnum:
		return normalizePGStringDefault(expr) == c.defaultVal.value
	default:
		return false
	}
}

func normalizePGNumericDefault(expr string) string {
	s := stripPGTypeCast(expr)
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		s = strings.TrimSpace(s[1 : len(s)-1])
		s = stripPGTypeCast(s)
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		s = strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	return strings.TrimSpace(s)
}

func normalizePGStringDefault(expr string) string {
	s := stripPGTypeCast(expr)
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	return s
}

func stripPGTypeCast(expr string) string {
	// Remove trailing ::type cast outside of single-quoted string literals.
	inQuote := false
	for i := 0; i < len(expr); i++ {
		if expr[i] == '\'' {
			if inQuote && i+1 < len(expr) && expr[i+1] == '\'' {
				i++
				continue
			}
			inQuote = !inQuote
		} else if !inQuote && expr[i] == ':' && i+1 < len(expr) && expr[i+1] == ':' {
			return strings.TrimSpace(expr[:i])
		}
	}
	return strings.TrimSpace(expr)
}

func (f databaseField) mismatchReason(c column) string {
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
	if f.unique != (c.unique || c.primaryKey) {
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
