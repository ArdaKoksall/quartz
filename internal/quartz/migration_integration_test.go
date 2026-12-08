package quartz

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestPostgresWorkflow(t *testing.T) {
	ctx, _, _ := testDatabase(t)
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	t.Setenv("QUARTZ_MIGRATION_AUTHOR", "Quartz tests")
	if err := Scaffold(); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(ctx); err != nil {
		t.Fatalf("retry init: %v", err)
	}
	assertStatus(t, ctx, []MigrationStatus{{"0_init", true}})

	writeTestFile(t, schemaPath, `
		table Post {
			Int id: @id @default(autoinc())
			Int author: @references(User.id)
			String? title
			Boolean published
			Float score
			DateTime createdAt
		}
		table User {
			Int id: @id @default(autoinc())
			String email: @unique
			String? nickname
		}
		table Empty {}
	`)
	path, err := PlanMigration(ctx, "posts")
	if err != nil || filepath.Base(filepath.Dir(path)) != "1_posts" {
		t.Fatalf("plan posts: %q, %v", path, err)
	}
	assertStatus(t, ctx, []MigrationStatus{{"0_init", true}, {"1_posts", false}})
	if _, err := PlanMigration(ctx, "pending"); err == nil || !strings.Contains(err.Error(), "pending migrations") {
		t.Fatalf("plan with pending migration: %v", err)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- Migrate(ctx, false) }()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatalf("concurrent migration apply: %v", err)
		}
	}
	if path, err := PlanMigration(ctx, "unchanged"); err != nil || path != "" {
		t.Fatalf("expected no changes after apply, got %q, %v", path, err)
	}
	assertStatus(t, ctx, []MigrationStatus{{"0_init", true}, {"1_posts", true}})
	if _, err := Generate(); err != nil {
		t.Fatal(err)
	}
	runGeneratedClientTest(t, repo)

	// A failing script and an explicit COMMIT each leave schema and history intact.
	dir := filepath.Join(migrationsDir, "2_bad")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	conn, err := Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	for _, statement := range []string{"SELECT no_such_function()", "COMMIT"} {
		writeTestFile(t, filepath.Join(dir, migrationSQLFile), "CREATE TABLE doomed (id integer); "+statement+";")
		if err := Migrate(ctx, false); err == nil {
			t.Fatalf("accepted script containing %s", statement)
		}
		var count int
		if err := conn.QueryRow(ctx, "SELECT count(*) FROM pg_catalog.pg_class WHERE relname = 'doomed'").Scan(&count); err != nil || count != 0 {
			t.Fatalf("failed migration left its table behind: %d, %v", count, err)
		}
	}

	writeTestFile(t, filepath.Join(dir, migrationSQLFile), "ALTER TABLE \"Post\" ADD COLUMN note text;")
	if err := Migrate(ctx, false); err != nil {
		t.Fatalf("retry after fixing the SQL: %v", err)
	}
	if _, err := PlanMigration(ctx, "removed"); err == nil || !strings.Contains(err.Error(), "missing from the Quartz schema") {
		t.Fatalf("expected plan to detect the extra column: %v", err)
	}
	writeTestFile(t, filepath.Join(dir, migrationSQLFile), "SELECT 1;")
	if err := Migrate(ctx, false); err == nil || !strings.Contains(err.Error(), "was modified") {
		t.Fatalf("expected edited migration rejection, got %v", err)
	}
}

func TestPostgresLegacyBaseline(t *testing.T) {
	ctx, admin, database := testDatabase(t)
	t.Chdir(t.TempDir())
	if err := Scaffold(); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{database}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	if err := ensureInitialMigration(ctx); err != nil {
		t.Fatal(err)
	}
	conn, err := Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	// Simulate a pre-0.1.0 workspace whose initial SQL cannot be replayed.
	sql := "CREATE TABLE legacy (id integer); INSERT INTO legacy VALUES (1);"
	writeTestFile(t, filepath.Join(migrationsDir, initialMigrationDirName, migrationSQLFile), sql)
	if _, err := conn.Exec(ctx, sql); err != nil {
		t.Fatal(err)
	}
	assertStatus(t, ctx, []MigrationStatus{{"0_init", false}})
	if err := Migrate(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(ctx); err != nil {
		t.Fatalf("init after baseline: %v", err)
	}
	var count int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM legacy").Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected one legacy row, got %d, %v", count, err)
	}
}

func testDatabase(t *testing.T) (context.Context, *pgx.Conn, string) {
	t.Helper()
	adminURL := os.Getenv("QUARTZ_TEST_DATABASE_URL")
	if adminURL == "" {
		t.Skip("set QUARTZ_TEST_DATABASE_URL to run the PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	t.Cleanup(cancel)
	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	database := fmt.Sprintf("quartz_test_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := admin.Exec(cleanup, "DROP DATABASE IF EXISTS "+pgx.Identifier{database}.Sanitize()+" WITH (FORCE)"); err != nil {
			t.Errorf("drop test database: %v", err)
		}
		_ = admin.Close(cleanup)
	})
	workspaceURL, err := url.Parse(adminURL)
	if err != nil {
		t.Fatal(err)
	}
	workspaceURL.Path = "/" + database
	t.Setenv("DATABASE_URL", workspaceURL.String())
	return ctx, admin, database
}

func assertStatus(t *testing.T, ctx context.Context, want []MigrationStatus) {
	t.Helper()
	status, err := Status(ctx)
	if err != nil || !slices.Equal(status, want) {
		t.Fatalf("status = %v, %v; want %v", status, err, want)
	}
}

func runGeneratedClientTest(t *testing.T, repo string) {
	t.Helper()
	for _, file := range []string{"go.mod", "go.sum", "internal/quartz/testdata/client_test.go"} {
		body, err := os.ReadFile(filepath.Join(repo, file))
		if err != nil {
			t.Fatal(err)
		}
		target := file
		if filepath.Base(file) == "client_test.go" {
			target = filepath.Join("quartzgen", "client_test.go")
		}
		writeTestFile(t, target, string(body))
	}
	if output, err := exec.CommandContext(t.Context(), "go", "test", "./quartzgen").CombinedOutput(); err != nil {
		t.Fatalf("generated client test: %v\n%s", err, output)
	}
}
