package quartz

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Scaffold creates starter workspace files and keeps any existing files.
func Scaffold() error {
	paths := workspacePaths()
	files := []struct{ path, content string }{
		{"config.quartz", "databaseUrl: env(\"DATABASE_URL\")\n"},
		{".env.example", "DATABASE_URL=postgres://postgres:postgres@localhost:5432/quartz_app?sslmode=disable\n"},
		{".gitignore", ".env\n"},
		{paths.SchemaPath, "table User {\n  Int id: @id @default(autoinc())\n  String email: @unique\n}\n"},
	}
	for _, file := range files {
		if err := os.MkdirAll(filepath.Dir(file.path), 0755); err != nil {
			return err
		}
		handle, err := os.OpenFile(file.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if errors.Is(err, os.ErrExist) {
			info, statErr := os.Stat(file.path)
			if statErr != nil {
				return statErr
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("%s is not a regular file", file.path)
			}
			continue
		}
		if err != nil {
			return err
		}
		_, writeErr := handle.WriteString(file.content)
		closeErr := handle.Close()
		if err := errors.Join(writeErr, closeErr); err != nil {
			return errors.Join(err, os.Remove(file.path))
		}
	}
	return nil
}

// Validate checks workspace configuration and schema without contacting a database.
func Validate() error {
	if _, err := readDatabaseKey(); err != nil {
		return err
	}
	doc, err := readSchema()
	if err != nil {
		return err
	}
	_, err = makeClientSchema(doc)
	return err
}
