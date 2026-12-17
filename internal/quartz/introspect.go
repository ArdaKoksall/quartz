package quartz

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
)

// IntrospectResult holds the generated Quartz schema and any non-fatal mapping notes.
type IntrospectResult struct {
	Schema   string
	Warnings []string
}

const introspectEnumsSQL = `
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

const introspectTablesSQL = `
SELECT c.relname::text,
       COALESCE(a.attname::text, ''),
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
WHERE n.nspname = pg_catalog.current_schema() AND c.relkind IN ('r', 'p')
ORDER BY c.relname, a.attnum
`

const introspectCompositePKsSQL = `
SELECT c.relname::text,
       ARRAY(SELECT a.attname::text
             FROM unnest(i.indkey) WITH ORDINALITY AS k(attnum, ord)
             JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attnum = k.attnum
             WHERE k.ord <= i.indnkeyatts
             ORDER BY k.ord)
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_index i ON i.indrelid = c.oid
WHERE n.nspname = pg_catalog.current_schema()
  AND c.relkind IN ('r', 'p')
  AND i.indisvalid
  AND i.indisprimary
  AND i.indnkeyatts > 1
ORDER BY c.relname
`

const introspectIndexesSQL = `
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
  AND c.relkind IN ('r', 'p')
  AND i.indisvalid
  AND NOT i.indisprimary
  AND i.indpred IS NULL
  AND i.indexprs IS NULL
ORDER BY c.relname, i.indisunique DESC, 3
`

const introspectChecksSQL = `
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

func isValidQuartzIdent(name string) bool {
	if name == "" || len(name) > 63 {
		return false
	}
	for i, r := range name {
		if i == 0 {
			if !unicode.IsLetter(r) && r != '_' {
				return false
			}
		} else {
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
				return false
			}
		}
	}
	return true
}

// Introspect reads the current PostgreSQL schema and produces a Quartz schema definition.
func Introspect(ctx context.Context) (IntrospectResult, error) {
	conn, err := Connect(ctx)
	if err != nil {
		return IntrospectResult{}, err
	}
	defer conn.Close(context.Background())

	var result IntrospectResult
	err = pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var doc schemaDoc
		enumSet := make(map[string]enumDef)

		enumRows, err := tx.Query(ctx, introspectEnumsSQL)
		if err != nil {
			return err
		}
		for enumRows.Next() {
			var e enumDef
			if err := enumRows.Scan(&e.name, &e.values); err != nil {
				enumRows.Close()
				return err
			}
			if !isValidQuartzIdent(e.name) {
				result.Warnings = append(result.Warnings, fmt.Sprintf("enum %q is not a valid Quartz identifier and will require manual editing", e.name))
			}
			for _, v := range e.values {
				if !isValidQuartzIdent(v) {
					result.Warnings = append(result.Warnings, fmt.Sprintf("enum %s value %q is not a valid Quartz identifier and will require manual editing", e.name, v))
				}
			}
			doc.enums = append(doc.enums, e)
			enumSet[e.name] = e
		}
		if err := enumRows.Err(); err != nil {
			enumRows.Close()
			return err
		}
		enumRows.Close()

		tableOrder := []string{}
		tableMap := make(map[string]*table)

		rows, err := tx.Query(ctx, introspectTablesSQL)
		if err != nil {
			return err
		}
		for rows.Next() {
			var tableName, colName string
			var f databaseField
			if err := rows.Scan(&tableName, &colName, &f.sqlType, &f.typeKind, &f.typeName, &f.typeLocal,
				&f.nullable, &f.identity, &f.defaultExpr, &f.primaryKey, &f.unique, &f.references); err != nil {
				rows.Close()
				return err
			}
			t, ok := tableMap[tableName]
			if !ok {
				if !isValidQuartzIdent(tableName) {
					result.Warnings = append(result.Warnings, fmt.Sprintf("table %q is not a valid Quartz identifier and will require manual editing", tableName))
				}
				t = &table{name: tableName}
				tableMap[tableName] = t
				tableOrder = append(tableOrder, tableName)
			}
			if colName == "" {
				continue
			}
			if !isValidQuartzIdent(colName) {
				result.Warnings = append(result.Warnings, fmt.Sprintf("%s.%s is not a valid Quartz identifier and will require manual editing", tableName, colName))
			}
			col, warnings := introspectColumn(tableName, colName, f, enumSet)
			result.Warnings = append(result.Warnings, warnings...)
			t.columns = append(t.columns, col)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		// Detect composite primary keys (Quartz currently supports single-column @id; map composite PKs as @@unique with warning).
		cpkRows, err := tx.Query(ctx, introspectCompositePKsSQL)
		if err != nil {
			return err
		}
		for cpkRows.Next() {
			var tableName string
			var cols []string
			if err := cpkRows.Scan(&tableName, &cols); err != nil {
				cpkRows.Close()
				return err
			}
			if t, ok := tableMap[tableName]; ok && len(cols) > 1 {
				result.Warnings = append(result.Warnings, fmt.Sprintf("%s has a composite primary key (%s), which Quartz mapped to @@unique(%s)", tableName, strings.Join(cols, ", "), strings.Join(cols, ", ")))
				t.indexes = append(t.indexes, tableIndex{columns: cols, unique: true})
			}
		}
		if err := cpkRows.Err(); err != nil {
			cpkRows.Close()
			return err
		}
		cpkRows.Close()

		idxRows, err := tx.Query(ctx, introspectIndexesSQL)
		if err != nil {
			return err
		}
		for idxRows.Next() {
			var tableName string
			var unique bool
			var cols []string
			if err := idxRows.Scan(&tableName, &unique, &cols); err != nil {
				idxRows.Close()
				return err
			}
			t, ok := tableMap[tableName]
			if !ok || len(cols) == 0 {
				continue
			}
			if len(cols) == 1 {
				// Single-column unique is already represented as @unique on the column.
				if unique {
					continue
				}
				for i := range t.columns {
					if t.columns[i].name == cols[0] && !t.columns[i].primaryKey && !t.columns[i].unique {
						t.columns[i].index = true
						break
					}
				}
				continue
			}
			ti := tableIndex{columns: cols, unique: unique}
			if !slices.ContainsFunc(t.indexes, func(existing tableIndex) bool {
				return existing.unique == ti.unique && slices.Equal(existing.columns, ti.columns)
			}) {
				t.indexes = append(t.indexes, ti)
			}
		}
		if err := idxRows.Err(); err != nil {
			idxRows.Close()
			return err
		}
		idxRows.Close()

		chkRows, err := tx.Query(ctx, introspectChecksSQL)
		if err != nil {
			return err
		}
		for chkRows.Next() {
			var tableName, conName, def string
			if err := chkRows.Scan(&tableName, &conName, &def); err != nil {
				chkRows.Close()
				return err
			}
			t, ok := tableMap[tableName]
			if !ok {
				continue
			}
			colName, fc, tc, mapped := introspectPGCheck(def, t.columns, enumSet)
			if !mapped {
				result.Warnings = append(result.Warnings, fmt.Sprintf("%s check constraint %q (%s) could not be mapped to a Quartz constraint", tableName, conName, def))
				continue
			}
			if fc != nil {
				for i := range t.columns {
					if t.columns[i].name == colName {
						if !slices.ContainsFunc(t.columns[i].checks, func(existing fieldCheck) bool {
							return existing.kind == fc.kind
						}) {
							t.columns[i].checks = append(t.columns[i].checks, *fc)
							sortFieldChecks(t.columns[i].checks)
						}
						break
					}
				}
			} else if tc != nil {
				key := tc.expr.quartzExpr()
				if !slices.ContainsFunc(t.checks, func(existing tableCheck) bool {
					return existing.expr.quartzExpr() == key
				}) {
					t.checks = append(t.checks, *tc)
				}
			}
		}
		if err := chkRows.Err(); err != nil {
			chkRows.Close()
			return err
		}
		chkRows.Close()

		// Validate all introspected foreign keys against resolved target tables/columns
		// so introspect never emits an @references that Quartz cannot parse.
		for _, name := range tableOrder {
			t := tableMap[name]
			for i := range t.columns {
				col := &t.columns[i]
				if col.reference == nil {
					continue
				}
				target, ok := tableMap[col.reference.table]
				if !ok || !target.validReference(*col) {
					result.Warnings = append(result.Warnings, fmt.Sprintf("%s.%s foreign key to %s.%s was omitted (target must be a local @id or @unique column of matching Quartz type)",
						t.name, col.name, col.reference.table, col.reference.field))
					col.reference = nil
				}
			}
			doc.tables = append(doc.tables, *t)
		}
		result.Schema = formatSchemaDoc(doc)
		return nil
	})
	return result, err
}

// WriteIntrospectedSchema writes an introspected schema to the configured schema path.
func WriteIntrospectedSchema(content string) error {
	path := workspacePaths().SchemaPath
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0644)
}

func introspectColumn(tableName, colName string, f databaseField, enums map[string]enumDef) (column, []string) {
	var warnings []string
	typ, ok := mapPGTypeToQuartz(f, enums)
	fallbackType := false
	if !ok {
		warnings = append(warnings, fmt.Sprintf("%s.%s has unsupported PostgreSQL type %q; mapped to String", tableName, colName, f.sqlType))
		typ = fieldTypes["String"]
		fallbackType = true
	}
	col := column{
		name:       colName,
		typ:        typ,
		primaryKey: f.primaryKey,
		unique:     f.unique && !f.primaryKey,
		nullable:   f.nullable,
	}
	if f.identity == "d" || f.identity == "a" {
		if (typ.name == "Int" || typ.name == "BigInt") && !col.nullable {
			col.autoInc = true
		}
	} else if f.defaultExpr != "" {
		if !fallbackType {
			if def, ok := mapPGDefaultToQuartz(f.defaultExpr, typ, enums); ok {
				col.defaultVal = def
			} else if strings.HasPrefix(f.defaultExpr, "nextval(") && (typ.name == "Int" || typ.name == "BigInt") && !col.nullable {
				col.autoInc = true
			} else {
				warnings = append(warnings, fmt.Sprintf("%s.%s default %q could not be mapped to a Quartz @default", tableName, colName, f.defaultExpr))
			}
		} else {
			warnings = append(warnings, fmt.Sprintf("%s.%s default %q could not be mapped to a Quartz @default", tableName, colName, f.defaultExpr))
		}
	}
	if len(f.references) > 0 {
		ref, ok := parseIntrospectedRef(f.references[0], col.nullable)
		if ok {
			col.reference = ref
		} else {
			warnings = append(warnings, fmt.Sprintf("%s.%s foreign key %q references another schema and was omitted", tableName, colName, f.references[0]))
		}
		if len(f.references) > 1 {
			warnings = append(warnings, fmt.Sprintf("%s.%s has %d foreign keys; only the first (%s) was mapped", tableName, colName, len(f.references), f.references[0]))
		}
	}
	return col, warnings
}

func mapPGTypeToQuartz(f databaseField, enums map[string]enumDef) (fieldType, bool) {
	if f.typeKind == "e" && f.typeLocal {
		if e, ok := enums[f.typeName]; ok {
			return fieldType{name: e.name, sql: pgx.Identifier{e.name}.Sanitize(), goType: goName(e.name), isEnum: true}, true
		}
	}
	base := f.sqlType
	if idx := strings.IndexByte(base, '('); idx >= 0 {
		base = strings.TrimSpace(base[:idx])
	}
	switch base {
	case "integer", "smallint":
		return fieldTypes["Int"], true
	case "bigint":
		return fieldTypes["BigInt"], true
	case "text", "character varying", "character", "citext":
		return fieldTypes["String"], true
	case "boolean":
		return fieldTypes["Boolean"], true
	case "double precision", "real":
		return fieldTypes["Float"], true
	case "numeric":
		return fieldTypes["Decimal"], true
	case "timestamp with time zone", "timestamp without time zone":
		return fieldTypes["DateTime"], true
	case "uuid":
		return fieldTypes["UUID"], true
	case "bytea":
		return fieldTypes["Bytes"], true
	case "jsonb", "json":
		return fieldTypes["Json"], true
	default:
		return fieldType{}, false
	}
}

func mapPGDefaultToQuartz(expr string, typ fieldType, enums map[string]enumDef) (*defaultExpr, bool) {
	trimmed := strings.TrimSpace(expr)
	switch typ.name {
	case "DateTime":
		if trimmed == "now()" || trimmed == "CURRENT_TIMESTAMP" {
			return &defaultExpr{kind: defaultNow}, true
		}
	case "UUID":
		if trimmed == "gen_random_uuid()" {
			return &defaultExpr{kind: defaultUUID}, true
		}
		if strings.HasPrefix(stripPGTypeCast(stripOuterParens(trimmed)), "'") {
			val := normalizePGStringDefault(trimmed)
			if isValidUUID(val) {
				return &defaultExpr{kind: defaultString, value: val}, true
			}
		}
	case "Boolean":
		if trimmed == "true" || trimmed == "false" {
			return &defaultExpr{kind: defaultBool, value: trimmed}, true
		}
	case "Int", "BigInt":
		norm := normalizePGNumericDefault(trimmed)
		if isStrictSQLInt(norm) {
			if typ.name == "Int" {
				if _, err := strconv.ParseInt(norm, 10, 32); err == nil {
					return &defaultExpr{kind: defaultInt, value: norm}, true
				}
			} else {
				if _, err := strconv.ParseInt(norm, 10, 64); err == nil {
					return &defaultExpr{kind: defaultInt, value: norm}, true
				}
			}
		}
	case "Float", "Decimal":
		norm := normalizePGNumericDefault(trimmed)
		if isStrictSQLInt(norm) {
			if _, err := strconv.ParseInt(norm, 10, 64); err == nil {
				return &defaultExpr{kind: defaultInt, value: norm}, true
			}
		}
		if isStrictSQLNumber(norm) {
			if typ.name == "Decimal" {
				return &defaultExpr{kind: defaultString, value: norm}, true
			}
			if _, err := strconv.ParseFloat(norm, 64); err == nil {
				return &defaultExpr{kind: defaultFloat, value: norm}, true
			}
		}
	case "String":
		if strings.HasPrefix(stripPGTypeCast(stripOuterParens(trimmed)), "'") {
			return &defaultExpr{kind: defaultString, value: normalizePGStringDefault(trimmed)}, true
		}
	case "Json":
		if strings.HasPrefix(stripPGTypeCast(stripOuterParens(trimmed)), "'") {
			val := normalizePGStringDefault(trimmed)
			if json.Valid([]byte(val)) {
				return &defaultExpr{kind: defaultString, value: val}, true
			}
		}
	default:
		if typ.isEnum {
			val := normalizePGStringDefault(trimmed)
			if e, ok := enums[typ.name]; ok && slices.Contains(e.values, val) {
				return &defaultExpr{kind: defaultEnum, value: val}, true
			}
		}
	}
	return nil, false
}

func parseIntrospectedRef(encoded string, nullable bool) (*reference, bool) {
	parts := strings.Split(encoded, "|")
	if len(parts) != 3 {
		return nil, false
	}
	targetParts := strings.Split(parts[0], ".")
	if len(targetParts) != 2 {
		return nil, false // Cross-schema FK
	}
	ref := &reference{
		table:    targetParts[0],
		field:    targetParts[1],
		onDelete: decodePGActionCode(parts[1]),
		onUpdate: decodePGActionCode(parts[2]),
	}
	if ref.onDelete == "SET NULL" && !nullable {
		ref.onDelete = ""
	}
	if ref.onUpdate == "SET NULL" && !nullable {
		ref.onUpdate = ""
	}
	return ref, true
}

func decodePGActionCode(code string) string {
	switch code {
	case "c":
		return "CASCADE"
	case "n":
		return "SET NULL"
	case "r":
		return "RESTRICT"
	default:
		return ""
	}
}
