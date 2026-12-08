package quartz

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

const migrationLock = "SELECT pg_catalog.pg_advisory_xact_lock(pg_catalog.hashtext('quartz init'))"

const createMigrationHistory = `
CREATE SCHEMA IF NOT EXISTS quartz_meta;
CREATE TABLE IF NOT EXISTS quartz_meta.migrations (
	version bigint PRIMARY KEY,
	name text NOT NULL,
	checksum text NOT NULL,
	applied_at timestamptz NOT NULL DEFAULT now()
)`

type MigrationStatus struct {
	Name    string
	Applied bool
}

// Migrate applies pending migrations or records a legacy initial migration.
func Migrate(ctx context.Context, baseline bool) error {
	migrations, err := readMigrations()
	if err != nil {
		return err
	}
	conn, err := Connect(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	return applyMigrations(ctx, conn, migrations, baseline)
}

func applyMigrations(ctx context.Context, conn *pgx.Conn, migrations []migration, baseline bool) error {
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, migrationLock); err != nil {
			return err
		}
		applied, err := appliedMigrations(ctx, tx, migrations)
		if err != nil {
			return err
		}
		end := len(migrations)
		if baseline {
			end = 1
		}
		if applied >= end {
			return nil
		}
		if applied == 0 {
			if _, err := tx.Exec(ctx, createMigrationHistory); err != nil {
				return fmt.Errorf("create Quartz migration history: %w", err)
			}
		}
		for _, migration := range migrations[applied:end] {
			if !baseline && strings.TrimSpace(migration.sql) != "" {
				if err := executeMigration(ctx, tx, migration.sql); err != nil {
					return fmt.Errorf("apply %s: %w", migration.name, err)
				}
			}
			_, err := tx.Exec(ctx, `INSERT INTO quartz_meta.migrations (version, name, checksum) VALUES ($1, $2, $3)`,
				migration.version, migration.name, migration.checksum())
			if err != nil {
				return fmt.Errorf("record %s: %w", migration.name, err)
			}
		}
		return nil
	})
}

func executeMigration(ctx context.Context, tx pgx.Tx, sql string) error {
	// Pass the script as a parameter. PL/pgSQL EXECUTE rejects transaction
	// commands in the script so it cannot commit ahead of its history record.
	if _, err := tx.Exec(ctx, `SELECT pg_catalog.set_config('quartz.migration_sql', $1, true)`, sql); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DO $quartz$ BEGIN EXECUTE pg_catalog.current_setting('quartz.migration_sql'); END $quartz$`)
	return err
}

// Status reads the database's migration history without changing it.
func Status(ctx context.Context) ([]MigrationStatus, error) {
	migrations, err := readMigrations()
	if err != nil {
		return nil, err
	}
	conn, err := Connect(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close(context.Background())
	var applied int
	err = pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		applied, err = appliedMigrations(ctx, tx, migrations)
		return err
	})
	if err != nil {
		return nil, err
	}
	status := make([]MigrationStatus, len(migrations))
	for i, migration := range migrations {
		status[i] = MigrationStatus{migration.name, i < applied}
	}
	return status, nil
}

func appliedMigrations(ctx context.Context, tx pgx.Tx, migrations []migration) (int, error) {
	var hasHistory bool
	err := tx.QueryRow(ctx, `SELECT pg_catalog.to_regclass('quartz_meta.migrations') IS NOT NULL`).Scan(&hasHistory)
	if err != nil || !hasHistory {
		return 0, err
	}
	rows, err := tx.Query(ctx, `SELECT version, name, checksum FROM quartz_meta.migrations ORDER BY version`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	applied := 0
	for rows.Next() {
		var version int64
		var name, checksum string
		if err := rows.Scan(&version, &name, &checksum); err != nil {
			return 0, err
		}
		if applied >= len(migrations) || migrations[applied].version != version || migrations[applied].name != name {
			return 0, fmt.Errorf("migration history differs at %q: restore the applied migration order and names", name)
		}
		if migrations[applied].checksum() != checksum {
			return 0, fmt.Errorf("applied migration %q was modified: restore its original SQL", name)
		}
		applied++
	}
	return applied, rows.Err()
}

func (m migration) checksum() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(m.sql)))
}
