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
	migrationDownSQLFile    = "down.sql"
	migrationMetadataFile   = "migration.quartz"
)

var migrationsDir = filepath.Join(filepath.Dir(schemaPath), "migrations")
var migrationNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
var migrationDirPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)_([a-z][a-z0-9_]{0,62})$`)

type migration struct {
	version int64
	name    string
	sql     string
	downSQL string
}

func currentMigrationsDir() string {
	return workspacePaths().MigrationsDir
}

func ensureInitialMigration(ctx context.Context) error {
	dirRoot := currentMigrationsDir()
	migrationDir := filepath.Join(dirRoot, initialMigrationDirName)
	if _, err := os.Stat(migrationDir); errors.Is(err, os.ErrNotExist) {
		doc, err := readSchema()
		if err != nil {
			return err
		}
		if err := writeMigration(ctx, migrationDir, initialMigrationName, initialSQL(doc), ""); err != nil {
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
	dirRoot := currentMigrationsDir()
	entries, err := os.ReadDir(dirRoot)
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
		file := filepath.Join(dirRoot, entry.Name(), migrationSQLFile)
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		sql := strings.ReplaceAll(string(data), "\r\n", "\n")
		if version != 0 {
			if strings.TrimSpace(sql) == "" {
				return nil, fmt.Errorf("%s is empty", file)
			}
			if strings.TrimSpace(stripSQLComments(sql)) == "" {
				return nil, fmt.Errorf("%s contains no SQL statements (only comments); add SQL before applying", file)
			}
		}
		var downSQL string
		downFile := filepath.Join(dirRoot, entry.Name(), migrationDownSQLFile)
		if downData, err := os.ReadFile(downFile); err == nil {
			downSQL = strings.ReplaceAll(string(downData), "\r\n", "\n")
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		migrations = append(migrations, migration{version: version, name: entry.Name(), sql: sql, downSQL: downSQL})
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

func writeMigration(ctx context.Context, migrationDir, name, sql, downSQL string) error {
	dirRoot := filepath.Dir(migrationDir)
	metadata := fmt.Sprintf("createdAt: %q\nname: %q\ncreatedBy: %q\n",
		time.Now().UTC().Format(time.RFC3339), name, migrationAuthor(ctx))

	if err := os.MkdirAll(dirRoot, 0755); err != nil {
		return err
	}
	stagingDir, err := os.MkdirTemp(dirRoot, ".migration-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stagingDir)
	if err := os.WriteFile(filepath.Join(stagingDir, migrationSQLFile), []byte(sql), 0644); err != nil {
		return err
	}
	if downSQL != "" {
		if err := os.WriteFile(filepath.Join(stagingDir, migrationDownSQLFile), []byte(downSQL), 0644); err != nil {
			return err
		}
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
	return NewMigrationWithDown(ctx, name, false)
}

// NewMigrationWithDown creates a numbered custom SQL migration template directory,
// optionally including a down.sql rollback template.
func NewMigrationWithDown(ctx context.Context, name string, withDown bool) (string, error) {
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
	dir := filepath.Join(currentMigrationsDir(), fmt.Sprintf("%d_%s", last+1, name))
	template := fmt.Sprintf("-- Custom migration: %s\n-- Write transactional PostgreSQL statements below.\n", name)
	var downTemplate string
	if withDown {
		downTemplate = fmt.Sprintf("-- Rollback for migration: %s\n-- Write transactional PostgreSQL statements to reverse migration.sql.\n", name)
	}
	if err := writeMigration(ctx, dir, name, template, downTemplate); err != nil {
		return "", err
	}
	return filepath.Join(dir, migrationSQLFile), nil
}

// stripSQLComments removes PostgreSQL -- line comments and nested /* ... */ block comments
// while preserving single-quoted strings, double-quoted identifiers, and dollar-quoted strings.
func stripSQLComments(sql string) string {
	var out strings.Builder
	out.Grow(len(sql))
	i := 0
	for i < len(sql) {
		c := sql[i]
		// Single-quoted string literal
		if c == '\'' {
			out.WriteByte(c)
			i++
			for i < len(sql) {
				out.WriteByte(sql[i])
				if sql[i] == '\'' {
					i++
					if i < len(sql) && sql[i] == '\'' {
						out.WriteByte(sql[i])
						i++
						continue
					}
					break
				}
				i++
			}
			continue
		}
		// Double-quoted identifier
		if c == '"' {
			out.WriteByte(c)
			i++
			for i < len(sql) {
				out.WriteByte(sql[i])
				if sql[i] == '"' {
					i++
					if i < len(sql) && sql[i] == '"' {
						out.WriteByte(sql[i])
						i++
						continue
					}
					break
				}
				i++
			}
			continue
		}
		// Dollar-quoted string ($tag$...$tag$)
		if c == '$' {
			if tag, ok := matchDollarTag(sql[i:]); ok {
				out.WriteString(tag)
				i += len(tag)
				if end := strings.Index(sql[i:], tag); end >= 0 {
					out.WriteString(sql[i : i+end+len(tag)])
					i += end + len(tag)
				} else {
					out.WriteString(sql[i:])
					i = len(sql)
				}
				continue
			}
		}
		// Line comment --
		if c == '-' && i+1 < len(sql) && sql[i+1] == '-' {
			i += 2
			for i < len(sql) && sql[i] != '\n' {
				i++
			}
			continue
		}
		// Nested block comment /* ... */
		if c == '/' && i+1 < len(sql) && sql[i+1] == '*' {
			depth := 1
			i += 2
			for i < len(sql) && depth > 0 {
				if sql[i] == '/' && i+1 < len(sql) && sql[i+1] == '*' {
					depth++
					i += 2
				} else if sql[i] == '*' && i+1 < len(sql) && sql[i+1] == '/' {
					depth--
					i += 2
				} else {
					i++
				}
			}
			out.WriteByte(' ')
			continue
		}
		out.WriteByte(c)
		i++
	}
	return out.String()
}

func matchDollarTag(s string) (string, bool) {
	if len(s) < 2 || s[0] != '$' {
		return "", false
	}
	if s[1] == '$' {
		return "$$", true
	}
	// Tag starts with letter or underscore, followed by letters/digits/underscore, ending with $.
	c := s[1]
	if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_') {
		return "", false
	}
	for i := 2; i < len(s); i++ {
		ch := s[i]
		if ch == '$' {
			return s[:i+1], true
		}
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_') {
			return "", false
		}
	}
	return "", false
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
