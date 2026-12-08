package quartz

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"time"
)

const (
	initialMigrationName    = "init"
	initialMigrationDirName = "0_" + initialMigrationName
	migrationSQLFile        = "migration.sql"
	migrationMetadataFile   = "migration.quartz"
)

func loadInitialMigration(ctx context.Context) (string, error) {
	migrationsDir := filepath.Join(filepath.Dir(schemaPath), "migrations")
	migrationDir := filepath.Join(migrationsDir, initialMigrationDirName)
	if _, err := os.Stat(migrationDir); errors.Is(err, os.ErrNotExist) {
		if err := writeInitialMigration(ctx, migrationsDir, migrationDir); err != nil {
			return "", fmt.Errorf("create %s migration: %w", initialMigrationDirName, err)
		}
	} else if err != nil {
		return "", err
	}

	if _, err := os.Stat(filepath.Join(migrationDir, migrationMetadataFile)); err != nil {
		return "", err
	}
	sql, err := os.ReadFile(filepath.Join(migrationDir, migrationSQLFile))
	return string(sql), err
}

func writeInitialMigration(ctx context.Context, migrationsDir, migrationDir string) error {
	tables, err := readSchema()
	if err != nil {
		return err
	}

	var sql strings.Builder
	for _, table := range tables {
		sql.WriteString(table.createSQL() + ";\n")
	}
	metadata := fmt.Sprintf("createdAt: %q\nname: %q\ncreatedBy: %q\n",
		time.Now().UTC().Format(time.RFC3339), initialMigrationName, migrationAuthor(ctx))

	if err := os.MkdirAll(migrationsDir, 0755); err != nil {
		return err
	}
	stagingDir, err := os.MkdirTemp(migrationsDir, ".init-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stagingDir)
	if err := os.WriteFile(filepath.Join(stagingDir, migrationSQLFile), []byte(sql.String()), 0644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stagingDir, migrationMetadataFile), []byte(metadata), 0644); err != nil {
		return err
	}
	if err := os.Rename(stagingDir, migrationDir); err != nil {
		// A concurrent init may have published the complete migration first.
		if _, statErr := os.Stat(migrationDir); statErr != nil {
			return err
		}
	}
	return nil
}

func migrationAuthor(ctx context.Context) string {
	if name := strings.TrimSpace(os.Getenv("QUARTZ_MIGRATION_AUTHOR")); name != "" {
		return name
	}
	if output, err := exec.CommandContext(ctx, "git", "config", "--get", "user.name").Output(); err == nil {
		if name := strings.TrimSpace(string(output)); name != "" {
			return name
		}
	}
	if current, err := user.Current(); err == nil && current.Username != "" {
		return current.Username
	}
	return "unknown"
}
