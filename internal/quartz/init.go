package quartz

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Init creates the target database if needed and applies workspace migrations.
func Init(ctx context.Context) (string, error) {
	config, err := loadDatabaseConfig()
	if err != nil {
		return "", err
	}
	if err := ensureInitialMigration(ctx); err != nil {
		return "", err
	}
	migrations, err := readMigrations()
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

	if err := applyMigrations(ctx, conn, migrations, false); err != nil {
		return "", err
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
