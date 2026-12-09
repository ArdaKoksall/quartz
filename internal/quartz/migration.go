package quartz

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	initialMigrationName    = "init"
	initialMigrationDirName = "0_" + initialMigrationName
	migrationSQLFile        = "migration.sql"
	migrationMetadataFile   = "migration.quartz"
)

var migrationsDir = filepath.Join(filepath.Dir(schemaPath), "migrations")
var migrationNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
var migrationDirPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)_([a-z][a-z0-9_]{0,62})$`)

type migration struct {
	version int64
	name    string
	sql     string
}

func ensureInitialMigration(ctx context.Context) error {
	migrationDir := filepath.Join(migrationsDir, initialMigrationDirName)
	if _, err := os.Stat(migrationDir); errors.Is(err, os.ErrNotExist) {
		doc, err := readSchema()
		if err != nil {
			return err
		}
		if err := writeMigration(ctx, migrationDir, initialMigrationName, initialSQL(doc)); err != nil {
			// Another initializer may have published this migration first.
			if _, statErr := os.Stat(migrationDir); statErr != nil {
				return fmt.Errorf("create %s migration: %w", initialMigrationDirName, err)
			}
		}
	} else if err != nil {
		return err
	}
	_, err := os.Stat(filepath.Join(migrationDir, migrationSQLFile))
	return err
}

func readMigrations() ([]migration, error) {
	entries, err := os.ReadDir(migrationsDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("no migrations found; run quartz init first")
	}
	if err != nil {
		return nil, err
	}

	var migrations []migration
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		parts := migrationDirPattern.FindStringSubmatch(entry.Name())
		if parts == nil {
			return nil, fmt.Errorf("invalid migration directory %q: expected <number>_<snake_case_name>", entry.Name())
		}
		version, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid migration version in %q: %w", entry.Name(), err)
		}
		file := filepath.Join(migrationsDir, entry.Name(), migrationSQLFile)
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		sql := strings.ReplaceAll(string(data), "\r\n", "\n")
		if version != 0 && strings.TrimSpace(sql) == "" {
			return nil, fmt.Errorf("%s is empty", file)
		}
		migrations = append(migrations, migration{version, entry.Name(), sql})
	}
	slices.SortStableFunc(migrations, func(a, b migration) int {
		return cmp.Compare(a.version, b.version)
	})
	if len(migrations) == 0 || migrations[0].name != initialMigrationDirName {
		return nil, errors.New("missing initial migration 0_init; run quartz init first")
	}
	for i := 1; i < len(migrations); i++ {
		if migrations[i].version == migrations[i-1].version {
			return nil, fmt.Errorf("migrations %q and %q share a version", migrations[i-1].name, migrations[i].name)
		}
	}
	return migrations, nil
}

func writeMigration(ctx context.Context, migrationDir, name, sql string) error {
	metadata := fmt.Sprintf("createdAt: %q\nname: %q\ncreatedBy: %q\n",
		time.Now().UTC().Format(time.RFC3339), name, migrationAuthor(ctx))

	if err := os.MkdirAll(migrationsDir, 0755); err != nil {
		return err
	}
	stagingDir, err := os.MkdirTemp(migrationsDir, ".migration-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stagingDir)
	if err := os.WriteFile(filepath.Join(stagingDir, migrationSQLFile), []byte(sql), 0644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stagingDir, migrationMetadataFile), []byte(metadata), 0644); err != nil {
		return err
	}
	if err := os.Chmod(stagingDir, 0755); err != nil {
		return err
	}
	return os.Rename(stagingDir, migrationDir)
}

// NewMigration creates a numbered custom SQL migration template directory.
func NewMigration(ctx context.Context, name string) (string, error) {
	if !migrationNamePattern.MatchString(name) {
		return "", errors.New("migration name must start with a lowercase letter and use up to 63 lowercase letters, digits or underscores")
	}
	migrations, err := readMigrations()
	if err != nil {
		return "", err
	}
	last := migrations[len(migrations)-1].version
	if last == 1<<63-1 {
		return "", errors.New("migration version limit reached")
	}
	dir := filepath.Join(migrationsDir, fmt.Sprintf("%d_%s", last+1, name))
	template := fmt.Sprintf("-- Custom migration: %s\n-- Write transactional PostgreSQL statements below.\n", name)
	if err := writeMigration(ctx, dir, name, template); err != nil {
		return "", err
	}
	return filepath.Join(dir, migrationSQLFile), nil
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
