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

func connectMaintenance(ctx context.Context, config *pgx.ConnConfig) (*pgx.Conn, error) {
	candidates := []string{"postgres", "template1"}
	var firstErr error
	for _, dbName := range candidates {
		if config.Database == dbName {
			continue
		}
		maintenance := config.Copy()
		maintenance.Database = dbName
		conn, err := pgx.ConnectConfig(ctx, maintenance)
		if err == nil {
			return conn, nil
		}
		if firstErr == nil {
			firstErr = fmt.Errorf("connect to maintenance database %q: %w", dbName, err)
		}
		if ctx.Err() != nil {
			return nil, firstErr
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return nil, errors.New("no available maintenance database (tried postgres and template1)")
}

func createDatabase(ctx context.Context, config *pgx.ConnConfig) error {
	conn, err := connectMaintenance(ctx, config)
	if err != nil {
		return err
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
