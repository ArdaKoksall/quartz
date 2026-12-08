package quartz

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Init creates the target database if needed and applies the initial migration.
func Init(ctx context.Context) (string, error) {
	config, err := loadDatabaseConfig()
	if err != nil {
		return "", err
	}
	migrationSQL, err := loadInitialMigration(ctx)
	if err != nil {
		return "", err
	}

	conn, err := pgx.ConnectConfig(ctx, config)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "3D000" {
		if err := createDatabase(ctx, config); err != nil {
			return "", fmt.Errorf("create database %q: %w", config.Database, err)
		}
		conn, err = pgx.ConnectConfig(ctx, config)
	}
	if err != nil {
		return "", fmt.Errorf("connect to database %q: %w", config.Database, err)
	}
	defer conn.Close(context.Background())

	if strings.TrimSpace(migrationSQL) != "" {
		err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			// Serialize Quartz initializations against the same database.
			if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext('quartz init'))"); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, migrationSQL)
			return err
		})
		if err != nil {
			return "", fmt.Errorf("apply %s migration: %w", initialMigrationDirName, err)
		}
	}
	return config.Database, nil
}

func createDatabase(ctx context.Context, config *pgx.ConnConfig) error {
	maintenance := config.Copy()
	maintenance.Database = "postgres"
	conn, err := pgx.ConnectConfig(ctx, maintenance)
	if err != nil {
		return fmt.Errorf("connect to maintenance database %q: %w", maintenance.Database, err)
	}
	defer conn.Close(context.Background())

	name := pgx.Identifier{config.Database}.Sanitize()
	_, err = conn.Exec(ctx, "CREATE DATABASE "+name+" TEMPLATE template0")
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == "42P04" || (pgErr.Code == "23505" && pgErr.ConstraintName == "pg_database_datname_index")) {
		return nil // Another invocation created the database first.
	}
	return err
}
