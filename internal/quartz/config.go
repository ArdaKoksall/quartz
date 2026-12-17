package quartz

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/joho/godotenv"
)

const (
	defaultSchemaPath = "quartz/schema.quartz"
	defaultClientPath = "quartzgen/client.go"
	defaultSeedPath   = "quartz/seed.sql"
	configFileName    = "config.quartz"
)

var (
	envValuePattern  = regexp.MustCompile(`^env\s*\(\s*"([A-Za-z_][A-Za-z0-9_]*)"\s*\)$`)
	configKeyPattern = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_]*)\s*:\s*(.+)$`)
)

// WorkspaceConfig represents the parsed settings from config.quartz.
type WorkspaceConfig struct {
	DatabaseEnvKey string
	SchemaPath     string
	MigrationsDir  string
	OutputPath     string
	SeedPath       string
}

// Connect opens a connection to the current workspace database.
func Connect(ctx context.Context) (*pgx.Conn, error) {
	config, err := loadDatabaseConfig()
	if err != nil {
		return nil, err
	}
	return pgx.ConnectConfig(ctx, config)
}

func readWorkspaceConfig() (WorkspaceConfig, error) {
	raw, err := os.ReadFile(configFileName)
	if err != nil {
		return WorkspaceConfig{}, err
	}
	return parseWorkspaceConfig(string(raw))
}

func parseWorkspaceConfig(src string) (WorkspaceConfig, error) {
	stripped, err := stripConfigComments(src)
	if err != nil {
		return WorkspaceConfig{}, fmt.Errorf("%s: %w", configFileName, err)
	}
	cfg := WorkspaceConfig{
		SchemaPath: defaultSchemaPath,
		OutputPath: defaultClientPath,
		SeedPath:   defaultSeedPath,
	}
	seen := make(map[string]bool)
	hasMigrations := false
	for _, rawLine := range strings.Split(stripped, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		match := configKeyPattern.FindStringSubmatch(line)
		if match == nil {
			return WorkspaceConfig{}, fmt.Errorf("%s: invalid entry %q; expected key: value (for example databaseUrl: env(\"DATABASE_URL\"))", configFileName, line)
		}
		key := match[1]
		val := strings.TrimSpace(match[2])
		if seen[key] {
			return WorkspaceConfig{}, fmt.Errorf("%s: duplicate key %q", configFileName, key)
		}
		seen[key] = true
		switch key {
		case "databaseUrl":
			envMatch := envValuePattern.FindStringSubmatch(val)
			if envMatch == nil {
				return WorkspaceConfig{}, fmt.Errorf(`%s: expected databaseUrl: env("DATABASE_URL")`, configFileName)
			}
			cfg.DatabaseEnvKey = envMatch[1]
		case "schema":
			p, err := parseConfigPath(key, val)
			if err != nil {
				return WorkspaceConfig{}, err
			}
			cfg.SchemaPath = p
		case "migrations":
			p, err := parseConfigPath(key, val)
			if err != nil {
				return WorkspaceConfig{}, err
			}
			cfg.MigrationsDir = p
			hasMigrations = true
		case "output":
			p, err := parseConfigPath(key, val)
			if err != nil {
				return WorkspaceConfig{}, err
			}
			cfg.OutputPath = p
		case "seed":
			p, err := parseConfigPath(key, val)
			if err != nil {
				return WorkspaceConfig{}, err
			}
			cfg.SeedPath = p
		default:
			return WorkspaceConfig{}, fmt.Errorf("%s: unknown key %q; expected databaseUrl, schema, migrations, output, or seed", configFileName, key)
		}
	}
	if cfg.DatabaseEnvKey == "" {
		return WorkspaceConfig{}, errors.New(`config.quartz: expected databaseUrl: env("DATABASE_URL")`)
	}
	if !hasMigrations {
		cfg.MigrationsDir = filepath.Join(filepath.Dir(cfg.SchemaPath), "migrations")
	}
	return cfg, nil
}

func parseConfigPath(key, raw string) (string, error) {
	unquoted, err := strconv.Unquote(raw)
	if err != nil {
		return "", fmt.Errorf("%s: %s must be a quoted path string", configFileName, key)
	}
	unquoted = strings.TrimSpace(unquoted)
	if unquoted == "" || strings.ContainsRune(unquoted, 0) {
		return "", fmt.Errorf("%s: %s must be a non-empty path", configFileName, key)
	}
	cleaned := filepath.Clean(unquoted)
	if cleaned == "." {
		return "", fmt.Errorf("%s: %s must specify a file or directory path", configFileName, key)
	}
	return cleaned, nil
}

func workspacePaths() WorkspaceConfig {
	cfg, err := readWorkspaceConfig()
	if err == nil {
		return cfg
	}
	return WorkspaceConfig{
		SchemaPath:    defaultSchemaPath,
		MigrationsDir: filepath.Join(filepath.Dir(defaultSchemaPath), "migrations"),
		OutputPath:    defaultClientPath,
		SeedPath:      defaultSeedPath,
	}
}

func loadDatabaseConfig() (*pgx.ConnConfig, error) {
	key, err := readDatabaseKey()
	if err != nil {
		return nil, err
	}

	databaseURL, exists := os.LookupEnv(key)
	if !exists {
		dotenv, err := os.ReadFile(".env")
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		values, err := godotenv.Unmarshal(string(dotenv))
		if err != nil {
			return nil, errors.New("could not parse .env")
		}
		databaseURL = values[key]
	}
	if strings.TrimSpace(databaseURL) == "" {
		return nil, fmt.Errorf("set %s in the environment or .env", key)
	}

	parsedURL, err := url.Parse(databaseURL)
	if err != nil || (parsedURL.Scheme != "postgres" && parsedURL.Scheme != "postgresql") || len(parsedURL.Path) <= 1 {
		return nil, fmt.Errorf("%s must be a PostgreSQL URL with a database name in its path", key)
	}
	conn, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("%s has an invalid PostgreSQL connection configuration", key)
	}
	if conn.Database == "" || len(conn.Database) > 63 || strings.ContainsRune(conn.Database, 0) {
		return nil, fmt.Errorf("%s must specify a database name between 1 and 63 bytes without NUL characters", key)
	}
	return conn, nil
}

// TargetSummary returns a credential-free host:port/database string for prompts and diagnostics.
func TargetSummary() (hostPort, database string, err error) {
	cfg, err := loadDatabaseConfig()
	if err != nil {
		return "", "", err
	}
	host := cfg.Host
	if host == "" {
		host = "localhost"
	}
	return net.JoinHostPort(host, strconv.Itoa(int(cfg.Port))), cfg.Database, nil
}

func readDatabaseKey() (string, error) {
	cfg, err := readWorkspaceConfig()
	if err != nil {
		return "", err
	}
	return cfg.DatabaseEnvKey, nil
}

func stripConfigComments(src string) (string, error) {
	var out strings.Builder
	out.Grow(len(src))
	inString := false
	for i := 0; i < len(src); {
		if inString {
			ch := src[i]
			out.WriteByte(ch)
			i++
			if ch == '\\' && i < len(src) {
				out.WriteByte(src[i])
				i++
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		if src[i] == '"' {
			inString = true
			out.WriteByte('"')
			i++
			continue
		}
		if src[i] == '/' && i+1 < len(src) && src[i+1] == '/' {
			i += 2
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if src[i] == '/' && i+1 < len(src) && src[i+1] == '*' {
			i += 2
			closed := false
			for i+1 < len(src) {
				if src[i] == '*' && src[i+1] == '/' {
					i += 2
					closed = true
					break
				}
				i++
			}
			if !closed {
				return "", errors.New("unterminated block comment")
			}
			out.WriteByte(' ')
			continue
		}
		out.WriteByte(src[i])
		i++
	}
	if inString {
		return "", errors.New("unterminated string literal")
	}
	return out.String(), nil
}
