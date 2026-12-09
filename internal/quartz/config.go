package quartz

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/joho/godotenv"
)

var databaseURLExpression = regexp.MustCompile(`^\s*databaseUrl\s*:\s*env\s*\(\s*"([A-Za-z_][A-Za-z0-9_]*)"\s*\)\s*$`)

// Connect opens a connection to the current workspace database.
func Connect(ctx context.Context) (*pgx.Conn, error) {
	config, err := loadDatabaseConfig()
	if err != nil {
		return nil, err
	}
	return pgx.ConnectConfig(ctx, config)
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

func readDatabaseKey() (string, error) {
	config, err := os.ReadFile("config.quartz")
	if err != nil {
		return "", err
	}
	stripped, err := stripConfigComments(string(config))
	if err != nil {
		return "", fmt.Errorf("config.quartz: %w", err)
	}
	match := databaseURLExpression.FindStringSubmatch(stripped)
	if match == nil {
		return "", errors.New(`config.quartz: expected databaseUrl: env("DATABASE_URL")`)
	}
	return match[1], nil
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
	return out.String(), nil
}
