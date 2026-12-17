package quartz

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5"
)

// DoctorCheck represents a single workspace or database diagnostic result.
type DoctorCheck struct {
	Name   string
	Status string // "ok", "warn", "fail"
	Detail string
}

// DoctorReport holds all checks produced by Doctor.
type DoctorReport struct {
	Checks []DoctorCheck
}

// HasFailures reports whether any check failed.
func (r DoctorReport) HasFailures() bool {
	for _, c := range r.Checks {
		if c.Status == "fail" {
			return true
		}
	}
	return false
}

// Doctor inspects the workspace configuration, schema, PostgreSQL connectivity,
// migration history, schema drift, generated client freshness, and seed file.
func Doctor(ctx context.Context) DoctorReport {
	var report DoctorReport
	add := func(name, status, detail string) {
		report.Checks = append(report.Checks, DoctorCheck{Name: name, Status: status, Detail: detail})
	}

	// 1. config.quartz
	cfg, err := readWorkspaceConfig()
	if err != nil {
		add("config", "fail", err.Error())
		return report
	}
	add("config", "ok", fmt.Sprintf("databaseUrl=env(%q) schema=%s migrations=%s output=%s",
		cfg.DatabaseEnvKey, cfg.SchemaPath, cfg.MigrationsDir, cfg.OutputPath))

	// 2. Schema syntax + Go codegen validation
	doc, err := readSchema()
	schemaValid := false
	if err != nil {
		add("schema", "fail", err.Error())
	} else if _, err := makeClientSchema(doc); err != nil {
		add("schema", "fail", err.Error())
	} else {
		schemaValid = true
		add("schema", "ok", fmt.Sprintf("%d enum(s), %d table(s) valid", len(doc.enums), len(doc.tables)))
	}

	// 3. Database URL configuration
	dbCfg, err := loadDatabaseConfig()
	if err != nil {
		add("database_url", "fail", err.Error())
	} else {
		hostPort, dbName, _ := TargetSummary()
		add("database_url", "ok", fmt.Sprintf("target %s/%s", hostPort, dbName))
	}

	// 4. PostgreSQL connectivity & server info
	var conn *pgx.Conn
	if dbCfg != nil {
		conn, err = pgx.ConnectConfig(ctx, dbCfg)
		if err != nil {
			add("postgres", "fail", err.Error())
		} else {
			defer conn.Close(context.Background())
			var pgVersion, curSchema, curUser string
			var canCreateDB, isSuper bool
			err := conn.QueryRow(ctx, `
				SELECT current_setting('server_version'),
				       COALESCE(pg_catalog.current_schema(), ''),
				       current_user,
				       COALESCE(r.rolcreatedb, false),
				       COALESCE(r.rolsuper, false)
				FROM pg_catalog.pg_roles r
				WHERE r.rolname = current_user
			`).Scan(&pgVersion, &curSchema, &curUser, &canCreateDB, &isSuper)
			if err != nil {
				add("postgres", "warn", fmt.Sprintf("connected to %q, could not read role metadata: %v", dbCfg.Database, err))
			} else {
				priv := "no CREATEDB"
				if isSuper {
					priv = "SUPERUSER"
				} else if canCreateDB {
					priv = "CREATEDB"
				}
				add("postgres", "ok", fmt.Sprintf("PostgreSQL %s (schema=%s, role=%s, %s)", pgVersion, curSchema, curUser, priv))
			}
		}
	}

	// 5. Migrations (local + DB history)
	migrations, migErr := readMigrations()
	if migErr != nil {
		if _, statErr := os.Stat(cfg.MigrationsDir); errors.Is(statErr, os.ErrNotExist) {
			add("migrations", "warn", "no migrations directory yet (run quartz init)")
		} else {
			add("migrations", "fail", migErr.Error())
		}
	} else if conn != nil {
		var applied int
		err := pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
			var err error
			applied, err = appliedMigrations(ctx, tx, migrations)
			return err
		})
		if err != nil {
			add("migrations", "fail", err.Error())
		} else {
			pending := len(migrations) - applied
			if pending > 0 {
				add("migrations", "warn", fmt.Sprintf("%d applied, %d pending (run quartz migrate apply)", applied, pending))
			} else {
				add("migrations", "ok", fmt.Sprintf("%d applied, 0 pending (checksums verified)", applied))
			}
		}
	} else {
		add("migrations", "ok", fmt.Sprintf("%d local migration(s) valid (database not connected)", len(migrations)))
	}

	// 6. Schema vs. database drift
	if conn != nil && schemaValid {
		var state databaseState
		stateErr := pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
			var err error
			state, err = readFullDatabaseState(ctx, tx)
			return err
		})
		if stateErr != nil {
			add("drift", "fail", stateErr.Error())
		} else {
			diff := computeSchemaDiff(doc, state)
			if diff.HasDrift() {
				add("drift", "warn", fmt.Sprintf("%d difference(s) between %s and database (run quartz migrate diff)", len(diff.Items), cfg.SchemaPath))
			} else {
				add("drift", "ok", "database matches "+cfg.SchemaPath)
			}
		}
	}

	// 7. Generated client freshness
	if expected, genErr := generateClientSource(cfg.OutputPath); genErr == nil {
		existing, readErr := os.ReadFile(cfg.OutputPath)
		if errors.Is(readErr, os.ErrNotExist) {
			add("client", "warn", fmt.Sprintf("%s not generated yet (run quartz generate)", cfg.OutputPath))
		} else if readErr != nil {
			add("client", "fail", readErr.Error())
		} else if !bytes.Equal(existing, expected) {
			add("client", "warn", fmt.Sprintf("%s is out of date with %s (run quartz generate)", cfg.OutputPath, cfg.SchemaPath))
		} else {
			add("client", "ok", fmt.Sprintf("%s is up to date", cfg.OutputPath))
		}
	}

	// 8. Optional seed file
	if info, statErr := os.Stat(cfg.SeedPath); statErr == nil && info.Mode().IsRegular() {
		add("seed", "ok", fmt.Sprintf("%s present", cfg.SeedPath))
	} else {
		add("seed", "ok", fmt.Sprintf("no %s (optional)", cfg.SeedPath))
	}

	return report
}
