package quartz

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func isProtectedDatabase(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "postgres", "template0", "template1":
		return true
	default:
		return false
	}
}

// CreateDatabase creates the configured target PostgreSQL database without applying migrations.
// created is true when the database was newly created, false if it already existed.
func CreateDatabase(ctx context.Context) (database string, created bool, err error) {
	config, err := loadDatabaseConfig()
	if err != nil {
		return "", false, err
	}
	conn, err := connectMaintenance(ctx, config)
	if err != nil {
		return "", false, err
	}
	defer conn.Close(context.Background())

	var exists bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_catalog.pg_database WHERE datname = $1)`, config.Database).Scan(&exists); err != nil {
		return "", false, err
	}
	if exists {
		return config.Database, false, nil
	}
	name := pgx.Identifier{config.Database}.Sanitize()
	_, err = conn.Exec(ctx, "CREATE DATABASE "+name+" TEMPLATE template0")
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == "42P04" || (pgErr.Code == "23505" && pgErr.ConstraintName == "pg_database_datname_index")) {
		return config.Database, false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("create database %q: %w", config.Database, err)
	}
	return config.Database, true, nil
}

// DropDatabase drops the configured target PostgreSQL database.
// When force is true, active connections to the target database are terminated (WITH (FORCE)).
func DropDatabase(ctx context.Context, force bool) (database string, dropped bool, err error) {
	config, err := loadDatabaseConfig()
	if err != nil {
		return "", false, err
	}
	if isProtectedDatabase(config.Database) {
		return "", false, fmt.Errorf("refusing to drop protected PostgreSQL system database %q", config.Database)
	}
	conn, err := connectMaintenance(ctx, config)
	if err != nil {
		return "", false, err
	}
	defer conn.Close(context.Background())

	var exists bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_catalog.pg_database WHERE datname = $1)`, config.Database).Scan(&exists); err != nil {
		return "", false, err
	}
	if !exists {
		return config.Database, false, nil
	}

	stmt := "DROP DATABASE IF EXISTS " + pgx.Identifier{config.Database}.Sanitize()
	if force {
		stmt += " WITH (FORCE)"
	}
	if _, err := conn.Exec(ctx, stmt); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "55006" && !force {
			return "", false, fmt.Errorf("drop database %q: active connections exist (re-run with --force to terminate them): %w", config.Database, err)
		}
		return "", false, fmt.Errorf("drop database %q: %w", config.Database, err)
	}
	return config.Database, true, nil
}

// ResetOptions configures quartz db reset / quartz migrate reset.
type ResetOptions struct {
	Hard         bool
	SchemaOnly   bool
	Force        bool
	SkipSeed     bool
	SkipGenerate bool
}

// ResetResult summarizes the actions performed by ResetDatabase.
type ResetResult struct {
	Database          string
	RemovedMigrations int
	AppliedMigrations int
	Seeded            bool
	SeedPath          string
	GeneratedPath     string
}

// CountLocalMigrations returns the number of numbered migration directories currently on disk.
func CountLocalMigrations() (int, error) {
	entries, err := os.ReadDir(currentMigrationsDir())
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	count := 0
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && migrationDirPattern.MatchString(e.Name()) {
			count++
		}
	}
	return count, nil
}

// ResetDatabase resets the target database and re-applies migrations.
// With Hard=true, local migration directories are wiped and 0_init is regenerated from schema.quartz.
// With SchemaOnly=true, the current schema and quartz_meta are dropped and recreated in place
// (useful on managed PostgreSQL hosts where the role lacks DROP DATABASE / CREATEDB privileges).
func ResetDatabase(ctx context.Context, opts ResetOptions) (ResetResult, error) {
	config, err := loadDatabaseConfig()
	if err != nil {
		return ResetResult{}, err
	}
	if !opts.SchemaOnly && isProtectedDatabase(config.Database) {
		return ResetResult{}, fmt.Errorf("refusing to drop protected PostgreSQL system database %q (use --schema-only to wipe its schema instead)", config.Database)
	}

	// Validate workspace BEFORE performing any destructive action so broken schemas never wipe data.
	if opts.Hard {
		if err := Validate(); err != nil {
			return ResetResult{}, err
		}
	} else {
		if _, err := readMigrations(); err != nil {
			// If no migrations exist yet, validate schema.quartz so 0_init can be generated cleanly.
			if _, statErr := os.Stat(currentMigrationsDir()); errors.Is(statErr, os.ErrNotExist) {
				if valErr := Validate(); valErr != nil {
					return ResetResult{}, valErr
				}
			} else {
				return ResetResult{}, err
			}
		}
	}

	res := ResetResult{Database: config.Database}

	if opts.SchemaOnly {
		conn, err := pgx.ConnectConfig(ctx, config)
		if err != nil {
			return ResetResult{}, fmt.Errorf("connect to database %q: %w", config.Database, err)
		}
		err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			var curSchema string
			if err := tx.QueryRow(ctx, `SELECT pg_catalog.current_schema()`).Scan(&curSchema); err != nil {
				return err
			}
			if curSchema == "" || curSchema == "pg_catalog" || curSchema == "information_schema" {
				return fmt.Errorf("refusing to wipe schema %q", curSchema)
			}
			id := pgx.Identifier{curSchema}.Sanitize()
			if _, err := tx.Exec(ctx, "DROP SCHEMA "+id+" CASCADE"); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "CREATE SCHEMA "+id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "DROP SCHEMA IF EXISTS quartz_meta CASCADE"); err != nil {
				return err
			}
			return nil
		})
		_ = conn.Close(context.Background())
		if err != nil {
			return ResetResult{}, fmt.Errorf("wipe schema in %q: %w", config.Database, err)
		}
	} else {
		if _, _, err := DropDatabase(ctx, opts.Force); err != nil {
			return ResetResult{}, err
		}
		if err := createDatabase(ctx, config); err != nil {
			return ResetResult{}, fmt.Errorf("recreate database %q: %w", config.Database, err)
		}
	}

	if opts.Hard {
		removed, err := removeLocalMigrations()
		if err != nil {
			return ResetResult{}, fmt.Errorf("remove local migrations: %w", err)
		}
		res.RemovedMigrations = removed
	}

	if err := ensureInitialMigration(ctx); err != nil {
		return ResetResult{}, err
	}
	migrations, err := readMigrations()
	if err != nil {
		return ResetResult{}, err
	}

	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return ResetResult{}, fmt.Errorf("connect to database %q: %w", config.Database, err)
	}
	defer conn.Close(context.Background())

	if err := applyMigrations(ctx, conn, migrations, false); err != nil {
		return ResetResult{}, err
	}
	res.AppliedMigrations = len(migrations)

	if !opts.SkipSeed {
		seedPath := workspacePaths().SeedPath
		if info, statErr := os.Stat(seedPath); statErr == nil && info.Mode().IsRegular() {
			if _, err := SeedDatabase(ctx, seedPath); err != nil {
				return res, fmt.Errorf("seed %s: %w", seedPath, err)
			}
			res.Seeded = true
			res.SeedPath = seedPath
		}
	}

	if opts.Hard && !opts.SkipGenerate {
		path, err := Generate()
		if err != nil {
			return res, fmt.Errorf("generate client: %w", err)
		}
		res.GeneratedPath = path
	}
	return res, nil
}

func removeLocalMigrations() (int, error) {
	dirRoot := currentMigrationsDir()
	entries, err := os.ReadDir(dirRoot)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if !migrationDirPattern.MatchString(entry.Name()) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dirRoot, entry.Name())); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

// TruncateTables truncates the specified tables (or all tables in current_schema() if empty)
// using RESTART IDENTITY CASCADE.
func TruncateTables(ctx context.Context, requested []string) ([]string, error) {
	conn, err := Connect(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close(context.Background())

	var truncated []string
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT c.relname::text
			FROM pg_catalog.pg_class c
			JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = pg_catalog.current_schema() AND c.relkind IN ('r', 'p')
			ORDER BY c.relname
		`)
		if err != nil {
			return err
		}
		existing, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}

		targets := existing
		if len(requested) > 0 {
			targets = make([]string, 0, len(requested))
			seen := make(map[string]bool, len(requested))
			for _, name := range requested {
				if !slices.Contains(existing, name) {
					return fmt.Errorf("table %q does not exist in the current schema", name)
				}
				if !seen[name] {
					seen[name] = true
					targets = append(targets, name)
				}
			}
		}
		if len(targets) == 0 {
			return nil
		}
		quoted := make([]string, len(targets))
		for i, name := range targets {
			quoted[i] = pgx.Identifier{name}.Sanitize()
		}
		if _, err := tx.Exec(ctx, "TRUNCATE TABLE "+strings.Join(quoted, ", ")+" RESTART IDENTITY CASCADE"); err != nil {
			return err
		}
		truncated = targets
		return nil
	})
	return truncated, err
}

// SeedDatabase runs a SQL seed file (defaulting to workspacePaths().SeedPath) inside a transaction.
func SeedDatabase(ctx context.Context, filePath string) (string, error) {
	if strings.TrimSpace(filePath) == "" {
		filePath = workspacePaths().SeedPath
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return "", err
	}
	sql := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if strings.TrimSpace(stripSQLComments(sql)) == "" {
		return "", fmt.Errorf("%s contains no SQL statements", filePath)
	}
	conn, err := Connect(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Close(context.Background())

	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		return executeMigration(ctx, tx, sql)
	})
	if err != nil {
		return "", err
	}
	return filePath, nil
}

// ExecSQL executes an ad-hoc SQL script against the configured database.
func ExecSQL(ctx context.Context, sql string, noTx bool) error {
	normalized := strings.ReplaceAll(sql, "\r\n", "\n")
	if strings.TrimSpace(stripSQLComments(normalized)) == "" {
		return errors.New("SQL input contains no statements")
	}
	conn, err := Connect(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())

	if noTx {
		_, err = conn.Exec(ctx, normalized)
		return err
	}
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		return executeMigration(ctx, tx, normalized)
	})
}

// PushOptions configures quartz db push.
type PushOptions struct {
	DryRun         bool
	AcceptDataLoss bool
}

// PushSchema synchronizes quartz/schema.quartz directly to the PostgreSQL database
// without creating or modifying migration files.
func PushSchema(ctx context.Context, opts PushOptions) (string, error) {
	doc, err := readSchema()
	if err != nil {
		return "", err
	}
	if _, err := makeClientSchema(doc); err != nil {
		return "", err
	}
	config, err := loadDatabaseConfig()
	if err != nil {
		return "", err
	}
	conn, err := pgx.ConnectConfig(ctx, config)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "3D000" {
		if opts.DryRun {
			return initialSQL(doc), nil
		}
		if err := createDatabase(ctx, config); err != nil {
			return "", fmt.Errorf("create database %q: %w", config.Database, err)
		}
		conn, err = pgx.ConnectConfig(ctx, config)
	}
	if err != nil {
		return "", fmt.Errorf("connect to database %q: %w", config.Database, err)
	}
	defer conn.Close(context.Background())

	var planned string
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, migrationLock); err != nil {
			return err
		}
		var state databaseState
		if opts.AcceptDataLoss {
			state, err = readFullDatabaseState(ctx, tx)
		} else {
			state, err = readDatabaseState(ctx, tx, doc)
		}
		if err != nil {
			return err
		}
		sql, err := planChanges(doc, state, opts.AcceptDataLoss)
		if err != nil || sql == "" {
			return err
		}
		planned = sql
		if opts.DryRun {
			return nil
		}
		return executeMigration(ctx, tx, sql)
	})
	return planned, err
}
