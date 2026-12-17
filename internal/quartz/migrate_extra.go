package quartz

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// DiffItem describes a single schema vs. database discrepancy.
type DiffItem struct {
	Kind   string // "add", "change", "remove"
	Target string
	Detail string
}

// DiffReport holds all differences between quartz/schema.quartz and the live PostgreSQL database.
type DiffReport struct {
	Items      []DiffItem
	PlannedSQL string
	PlanError  string
}

// HasDrift reports whether any difference exists between the schema and the database.
func (r DiffReport) HasDrift() bool {
	return len(r.Items) > 0
}

// DiffSchema compares quartz/schema.quartz against the live PostgreSQL database without mutating it.
func DiffSchema(ctx context.Context) (DiffReport, error) {
	doc, err := readSchema()
	if err != nil {
		return DiffReport{}, err
	}
	conn, err := Connect(ctx)
	if err != nil {
		return DiffReport{}, err
	}
	defer conn.Close(context.Background())

	var state databaseState
	err = pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		state, err = readFullDatabaseState(ctx, tx)
		return err
	})
	if err != nil {
		return DiffReport{}, err
	}
	return computeSchemaDiff(doc, state), nil
}

func computeSchemaDiff(doc schemaDoc, state databaseState) DiffReport {
	var report DiffReport

	declaredEnums := make(map[string]bool, len(doc.enums))
	for _, e := range doc.enums {
		declaredEnums[e.name] = true
		existingVals, exists := state.enums[e.name]
		if !exists {
			report.Items = append(report.Items, DiffItem{Kind: "add", Target: "enum " + e.name, Detail: fmt.Sprintf("missing in database (values: %s)", strings.Join(e.values, ", "))})
			continue
		}
		for _, v := range e.values {
			if !slices.Contains(existingVals, v) {
				report.Items = append(report.Items, DiffItem{Kind: "add", Target: "enum " + e.name, Detail: fmt.Sprintf("missing value %q", v)})
			}
		}
		for _, v := range existingVals {
			if !slices.Contains(e.values, v) {
				report.Items = append(report.Items, DiffItem{Kind: "remove", Target: "enum " + e.name, Detail: fmt.Sprintf("extra database value %q not in schema", v)})
			}
		}
	}
	var extraEnums []string
	for name := range state.enums {
		if !declaredEnums[name] {
			extraEnums = append(extraEnums, name)
		}
	}
	for _, name := range sortStrings(extraEnums) {
		report.Items = append(report.Items, DiffItem{Kind: "remove", Target: "enum " + name, Detail: "present in database but missing from schema"})
	}

	declaredTables := make(map[string]bool, len(doc.tables))
	for _, t := range doc.tables {
		declaredTables[t.name] = true
		existingCols, exists := state.tables[t.name]
		if !exists {
			report.Items = append(report.Items, DiffItem{Kind: "add", Target: "table " + t.name, Detail: fmt.Sprintf("missing in database (%d column(s))", len(t.columns))})
			continue
		}
		declaredCols := make(map[string]bool, len(t.columns))
		for _, col := range t.columns {
			declaredCols[col.name] = true
			cur, ok := existingCols[col.name]
			if !ok {
				report.Items = append(report.Items, DiffItem{Kind: "add", Target: t.name + "." + col.name, Detail: fmt.Sprintf("column missing in database (%s)", col.typ.name)})
				continue
			}
			if reason := cur.mismatchReason(col, t.isSingleColUnique(col.name)); reason != "" {
				report.Items = append(report.Items, DiffItem{Kind: "change", Target: t.name + "." + col.name, Detail: reason})
			}
		}
		var extraCols []string
		for colName := range existingCols {
			if !declaredCols[colName] {
				extraCols = append(extraCols, colName)
			}
		}
		for _, colName := range sortStrings(extraCols) {
			report.Items = append(report.Items, DiffItem{Kind: "remove", Target: t.name + "." + colName, Detail: "column present in database but missing from schema"})
		}

		// CHECK constraints
		dropChks, addChks := planTableCheckChanges(t, state.checks[t.name])
		for _, stmt := range dropChks {
			report.Items = append(report.Items, DiffItem{Kind: "remove", Target: "table " + t.name, Detail: stmt})
		}
		for _, stmt := range addChks {
			report.Items = append(report.Items, DiffItem{Kind: "add", Target: "table " + t.name, Detail: stmt})
		}

		// Indexes & unique constraints
		existingIdxs := state.indexes[t.name]
		desiredIdxs := t.allIndexes()
		for _, idx := range desiredIdxs {
			if !hasMatchingIndex(existingIdxs, idx) {
				kind := "index"
				if idx.unique {
					kind = "unique constraint"
				}
				report.Items = append(report.Items, DiffItem{Kind: "add", Target: "table " + t.name, Detail: fmt.Sprintf("missing %s on (%s)", kind, strings.Join(idx.columns, ", "))})
			}
		}
		for _, cur := range existingIdxs {
			if isIndexDesired(t, desiredIdxs, cur) {
				continue
			}
			if cur.unique && len(cur.columns) == 1 {
				continue
			}
			kind := "index"
			if cur.unique {
				kind = "unique constraint"
			}
			report.Items = append(report.Items, DiffItem{Kind: "remove", Target: "table " + t.name, Detail: fmt.Sprintf("extra database %s %q on (%s)", kind, cur.name, strings.Join(cur.columns, ", "))})
		}
	}

	var extraTables []string
	for name := range state.tables {
		if !declaredTables[name] {
			extraTables = append(extraTables, name)
		}
	}
	for _, name := range sortStrings(extraTables) {
		report.Items = append(report.Items, DiffItem{Kind: "remove", Target: "table " + name, Detail: "present in database but missing from schema"})
	}

	if sql, err := planChanges(doc, state, true); err == nil {
		report.PlannedSQL = sql
	} else {
		report.PlanError = err.Error()
	}
	return report
}

// MigrateDevOptions configures quartz migrate dev.
type MigrateDevOptions struct {
	Name             string
	AllowDestructive bool
	SkipGenerate     bool
}

// MigrateDevResult summarizes the actions taken by MigrateDev.
type MigrateDevResult struct {
	Database      string
	PlannedPath   string
	GeneratedPath string
}

// MigrateDev runs the full development inner loop: validate -> init/apply pending -> plan -> apply -> generate.
func MigrateDev(ctx context.Context, opts MigrateDevOptions) (MigrateDevResult, error) {
	if opts.Name != "" && !migrationNamePattern.MatchString(opts.Name) {
		return MigrateDevResult{}, errors.New("migration name must start with a lowercase letter and use up to 63 lowercase letters, digits or underscores")
	}
	if err := Validate(); err != nil {
		return MigrateDevResult{}, err
	}
	db, err := Init(ctx)
	if err != nil {
		return MigrateDevResult{}, err
	}
	res := MigrateDevResult{Database: db}

	// Check if there are additional schema changes beyond the applied migrations.
	drySQL, err := PlanMigrationWithOptions(ctx, PlanOptions{
		DryRun:           true,
		AllowDestructive: opts.AllowDestructive,
	})
	if err != nil {
		return res, err
	}
	if drySQL != "" {
		name := opts.Name
		if name == "" {
			name = "sync_" + time.Now().UTC().Format("20060102_150405")
		}
		path, err := PlanMigrationWithOptions(ctx, PlanOptions{
			Name:             name,
			AllowDestructive: opts.AllowDestructive,
		})
		if err != nil {
			return res, err
		}
		res.PlannedPath = path
		if err := Migrate(ctx, false); err != nil {
			return res, err
		}
	}

	if !opts.SkipGenerate {
		path, err := Generate()
		if err != nil {
			return res, err
		}
		res.GeneratedPath = path
	}
	return res, nil
}

// ResolveMigration manually records a migration as applied (unapply=false)
// or removes its record from quartz_meta.migrations (unapply=true).
func ResolveMigration(ctx context.Context, migrationName string, unapply bool) error {
	if strings.TrimSpace(migrationName) == "" {
		return errors.New("migration name is required")
	}
	conn, err := Connect(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())

	return withMigrationSessionLock(ctx, conn, func() error {
		if unapply {
			return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
				var hasHistory bool
				if err := tx.QueryRow(ctx, `SELECT pg_catalog.to_regclass('quartz_meta.migrations') IS NOT NULL`).Scan(&hasHistory); err != nil {
					return err
				}
				if !hasHistory {
					return fmt.Errorf("migration history table quartz_meta.migrations does not exist")
				}
				tag, err := tx.Exec(ctx, `DELETE FROM quartz_meta.migrations WHERE name = $1`, migrationName)
				if err != nil {
					return err
				}
				if tag.RowsAffected() == 0 {
					return fmt.Errorf("migration %q is not recorded in quartz_meta.migrations", migrationName)
				}
				return nil
			})
		}

		migrations, err := readMigrations()
		if err != nil {
			return err
		}
		var target *migration
		for i := range migrations {
			if migrations[i].name == migrationName {
				target = &migrations[i]
				break
			}
		}
		if target == nil {
			return fmt.Errorf("migration %q not found in %s", migrationName, currentMigrationsDir())
		}

		return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, createMigrationHistory); err != nil {
				return fmt.Errorf("create Quartz migration history: %w", err)
			}
			var existingChecksum string
			err := tx.QueryRow(ctx, `SELECT checksum FROM quartz_meta.migrations WHERE version = $1`, target.version).Scan(&existingChecksum)
			if err == nil {
				if existingChecksum == target.checksum() {
					return nil // Already recorded with matching checksum.
				}
				return fmt.Errorf("migration %q is already recorded with a different checksum; unapply it first if you intend to replace it", target.name)
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO quartz_meta.migrations (version, name, checksum) VALUES ($1, $2, $3)`,
				target.version, target.name, target.checksum())
			return err
		})
	})
}

// VerifyResult summarizes local and (optional) database migration verification.
type VerifyResult struct {
	LocalCount   int
	AppliedCount int
	PendingCount int
	CheckedDB    bool
}

// VerifyMigrations validates local migration files, naming, ordering, and non-empty SQL.
// When offline is false, it also checks checksums and order against quartz_meta.migrations in PostgreSQL.
func VerifyMigrations(ctx context.Context, offline bool) (VerifyResult, error) {
	migrations, err := readMigrations()
	if err != nil {
		return VerifyResult{}, err
	}
	res := VerifyResult{LocalCount: len(migrations)}
	if offline {
		return res, nil
	}
	conn, err := Connect(ctx)
	if err != nil {
		return res, err
	}
	defer conn.Close(context.Background())

	var applied int
	err = pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		applied, err = appliedMigrations(ctx, tx, migrations)
		return err
	})
	if err != nil {
		return res, err
	}
	res.CheckedDB = true
	res.AppliedCount = applied
	res.PendingCount = len(migrations) - applied
	return res, nil
}
