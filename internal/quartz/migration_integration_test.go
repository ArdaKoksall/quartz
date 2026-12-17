package quartz

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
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
	// Migration directory should be readable with 0755 permissions (not 0700).
	info, err := os.Stat(filepath.Join(migrationsDir, initialMigrationDirName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0055 == 0 {
		t.Fatalf("expected migration directory to have group/other read+exec permissions, got %o", info.Mode().Perm())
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

func TestPostgresRichSchemaIntrospectAndPanel(t *testing.T) {
	ctx, _, dbName := testDatabase(t)
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	t.Setenv("QUARTZ_MIGRATION_AUTHOR", "Quartz tests")
	if err := Scaffold(); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, schemaPath, `
		enum Role {
			Admin
			Member
		}

		table Account {
			UUID id: @id @default(uuid())
			BigInt seq: @unique @default(autoinc())
			String email: @unique @minLen(5) @maxLen(64)
			Role role: @index @default(Member)
			Boolean active: @default(true)
			Decimal balance: @default("0.00") @nonNegative
			DateTime createdAt: @default(now())
			Json? meta
			Bytes? avatar

			@@index(role, createdAt)
		}

		table Session {
			Int id: @id @default(autoinc())
			UUID accountId: @references(Account.id, onDelete: Cascade)
			String token: @unique
			DateTime createdAt: @default(now())
		}

		table Empty {}
	`)
	if _, err := Init(ctx); err != nil {
		t.Fatal(err)
	}
	// Immediately after init, dry-run plan should report no additions (all defaults/enums/FKs/indexes match).
	drySQL, err := PlanMigrationDryRun(ctx)
	if err != nil || drySQL != "" {
		t.Fatalf("expected empty dry-run after init, got sql=%q err=%v", drySQL, err)
	}

	// Evolve schema: add enum value, add non-nullable column with default, add nullable column, add composite unique & index.
	writeTestFile(t, schemaPath, `
		enum Role {
			Admin
			Member
			Owner
		}

		table Account {
			UUID id: @id @default(uuid())
			BigInt seq: @unique @default(autoinc())
			String email: @unique @minLen(5) @maxLen(128)
			Role role: @index @default(Member)
			Boolean active: @default(true)
			Int loginCount: @default(0) @nonNegative
			String? bio: @maxLen(200)
			Decimal balance: @default("0.00") @nonNegative
			DateTime createdAt: @default(now())
			Json? meta
			Bytes? avatar

			@@index(role, createdAt)
			@@unique(email, role)
		}

		table Session {
			Int id: @id @default(autoinc())
			UUID accountId: @references(Account.id, onDelete: Cascade)
			String token: @unique
			DateTime createdAt: @default(now())
		}

		table Empty {}
	`)
	drySQL, err = PlanMigrationDryRun(ctx)
	if err != nil {
		t.Fatalf("dry-run plan: %v", err)
	}
	for _, want := range []string{
		`ALTER TYPE "Role" ADD VALUE IF NOT EXISTS 'Owner'`,
		`ALTER TABLE "Account" ADD COLUMN "loginCount" integer DEFAULT 0 NOT NULL`,
		`ALTER TABLE "Account" ADD COLUMN "bio" text`,
		`ALTER TABLE "Account" DROP CONSTRAINT "chk_Account_email_maxLen"`,
		`ALTER TABLE "Account" ADD CONSTRAINT "chk_Account_email_maxLen" CHECK (char_length("email") <= 128)`,
		`ALTER TABLE "Account" ADD CONSTRAINT "chk_Account_loginCount_nonNegative" CHECK ("loginCount" >= 0)`,
		`ALTER TABLE "Account" ADD CONSTRAINT "chk_Account_bio_maxLen" CHECK (char_length("bio") <= 200)`,
		`ALTER TABLE "Account" ADD UNIQUE ("email", "role")`,
	} {
		if !strings.Contains(drySQL, want) {
			t.Fatalf("dry-run missing %q:\n%s", want, drySQL)
		}
	}
	plannedPath, err := PlanMigration(ctx, "evolve_accounts")
	if err != nil || filepath.Base(filepath.Dir(plannedPath)) != "1_evolve_accounts" {
		t.Fatalf("plan evolve_accounts: %q, %v", plannedPath, err)
	}
	if err := Migrate(ctx, false); err != nil {
		t.Fatalf("apply evolve_accounts: %v", err)
	}
	if drySQL, err := PlanMigrationDryRun(ctx); err != nil || drySQL != "" {
		t.Fatalf("expected empty dry-run after apply, got sql=%q err=%v", drySQL, err)
	}

	// Introspect the live database and verify the resulting schema parses cleanly.
	intro, err := Introspect(ctx)
	if err != nil {
		t.Fatalf("introspect: %v", err)
	}
	if len(intro.Warnings) != 0 {
		t.Fatalf("unexpected introspect warnings: %v", intro.Warnings)
	}
	if _, err := parseSchema(strings.NewReader(intro.Schema)); err != nil {
		t.Fatalf("introspected schema failed to parse: %v\n%s", err, intro.Schema)
	}
	for _, want := range []string{"enum Role", "UUID id: @id @default(uuid())", "onDelete: Cascade", "@@unique(email, role)", "@minLen(5) @maxLen(128)", "@nonNegative"} {
		if !strings.Contains(intro.Schema, want) {
			t.Fatalf("introspected schema missing %q:\n%s", want, intro.Schema)
		}
	}

	// Generate client and run rich client integration test against Postgres 17.
	if _, err := Generate(); err != nil {
		t.Fatal(err)
	}
	runRichClientTest(t, repo)

	// Verify Quartz Panel HTTP API against real Postgres 17 (including 0-column Empty table and localhost host header).
	dbCfg, err := loadDatabaseConfig()
	if err != nil {
		t.Fatal(err)
	}
	poolCfg, err := pgxpool.ParseConfig(dbCfg.ConnString())
	if err != nil {
		t.Fatal(err)
	}
	poolCfg.ConnConfig = dbCfg
	poolCfg.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	store := panelStore{database: dbName, pool: pool}
	handler := store.handler("127.0.0.1:5556")

	// Reject untrusted Host header.
	req := httptest.NewRequest(http.MethodGet, "http://evil.example:5556/api/tables", nil)
	req.Host = "evil.example:5556"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("evil host status = %d, want 403", rec.Code)
	}

	// Accept localhost:5556 Host header.
	req = httptest.NewRequest(http.MethodGet, "http://localhost:5556/api/tables", nil)
	req.Host = "localhost:5556"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("localhost /api/tables status = %d: %s", rec.Code, rec.Body.String())
	}
	var tablesResp struct {
		Database string          `json:"database"`
		Tables   []panelRelation `json:"tables"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tablesResp); err != nil {
		t.Fatal(err)
	}
	var accountID, sessionID, emptyID uint32
	for _, rel := range tablesResp.Tables {
		if rel.Name == "Account" {
			accountID = rel.ID
		}
		if rel.Name == "Session" {
			sessionID = rel.ID
		}
		if rel.Name == "Empty" {
			emptyID = rel.ID
		}
	}
	if accountID == 0 || sessionID == 0 || emptyID == 0 {
		t.Fatalf("missing Account, Session, or Empty in panel tables: %+v", tablesResp.Tables)
	}

	// Verify Account page includes CHECK constraints in panel metadata.
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:5556/api/tables/%d", accountID), nil)
	req.Host = "127.0.0.1:5556"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Account page status = %d: %s", rec.Code, rec.Body.String())
	}
	var accountPage panelPage
	if err := json.Unmarshal(rec.Body.Bytes(), &accountPage); err != nil {
		t.Fatal(err)
	}
	if len(accountPage.Checks) < 4 {
		t.Fatalf("expected CHECK constraints on Account page, got %+v", accountPage.Checks)
	}

	// Verify Session page includes FK metadata, indexes, and totalCount.
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:5556/api/tables/%d", sessionID), nil)
	req.Host = "127.0.0.1:5556"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Session page status = %d: %s", rec.Code, rec.Body.String())
	}
	var sessionPage panelPage
	if err := json.Unmarshal(rec.Body.Bytes(), &sessionPage); err != nil {
		t.Fatal(err)
	}
	hasFK := false
	for _, col := range sessionPage.Columns {
		if col.Name == "accountId" && col.Reference == "Account.id" && col.ReferenceTableID != 0 {
			hasFK = true
		}
	}
	if !hasFK || len(sessionPage.Indexes) == 0 {
		t.Fatalf("expected FK and indexes on Session page: %+v", sessionPage)
	}

	// Verify zero-column Empty table does not fail in Panel!
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:5556/api/tables/%d", emptyID), nil)
	req.Host = "127.0.0.1:5556"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Empty table page status = %d: %s", rec.Code, rec.Body.String())
	}

	// Verify /api/migrations returns applied migrations.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:5556/api/migrations", nil)
	req.Host = "127.0.0.1:5556"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/migrations status = %d: %s", rec.Code, rec.Body.String())
	}
	var migResp panelMigrationsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &migResp); err != nil {
		t.Fatal(err)
	}
	if !migResp.Available || len(migResp.Migrations) != 2 {
		t.Fatalf("unexpected panel migrations: %+v", migResp)
	}
}

func TestPostgresConstraintsEndToEnd(t *testing.T) {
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
	writeTestFile(t, schemaPath, `
		table Event {
			Int id: @id @default(autoinc())
			String slug: @unique @minLen(3) @maxLen(30) @pattern("^[a-z0-9-]+$")
			Int price: @positive
			Int? discount: @nonNegative
			DateTime startAt
			DateTime endAt

			@@check(endAt > startAt)
			@@check(discount == null || discount <= price)
		}
	`)
	if _, err := Init(ctx); err != nil {
		t.Fatal(err)
	}
	if drySQL, err := PlanMigrationDryRun(ctx); err != nil || drySQL != "" {
		t.Fatalf("expected clean dry-run after init with constraints, got sql=%q err=%v", drySQL, err)
	}

	// Introspect must round-trip all field constraints and @@check expressions cleanly.
	intro, err := Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(intro.Warnings) != 0 {
		t.Fatalf("unexpected introspect warnings: %v", intro.Warnings)
	}
	for _, want := range []string{
		`@minLen(3) @maxLen(30) @pattern("^[a-z0-9-]+$")`,
		`@positive`,
		`@nonNegative`,
		`@@check(endAt > startAt)`,
		`@@check(discount == null || discount <= price)`,
	} {
		if !strings.Contains(intro.Schema, want) {
			t.Fatalf("introspected schema missing %q:\n%s", want, intro.Schema)
		}
	}

	// Remove @pattern and widen @maxLen(30) -> @maxLen(60); plan must auto-drop and re-add.
	writeTestFile(t, schemaPath, `
		table Event {
			Int id: @id @default(autoinc())
			String slug: @unique @minLen(3) @maxLen(60)
			Int price: @positive
			Int? discount: @nonNegative
			DateTime startAt
			DateTime endAt

			@@check(endAt > startAt)
			@@check(discount == null || discount <= price)
		}
	`)
	drySQL, err := PlanMigrationDryRun(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`ALTER TABLE "Event" DROP CONSTRAINT "chk_Event_slug_pattern"`,
		`ALTER TABLE "Event" DROP CONSTRAINT "chk_Event_slug_maxLen"`,
		`ALTER TABLE "Event" ADD CONSTRAINT "chk_Event_slug_maxLen" CHECK (char_length("slug") <= 60)`,
	} {
		if !strings.Contains(drySQL, want) {
			t.Fatalf("dry-run missing %q:\n%s", want, drySQL)
		}
	}
	if _, err := PlanMigration(ctx, "update_event_checks"); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, false); err != nil {
		t.Fatal(err)
	}
	if drySQL, err := PlanMigrationDryRun(ctx); err != nil || drySQL != "" {
		t.Fatalf("expected empty dry-run after applying check update/drop, got sql=%q err=%v", drySQL, err)
	}

	// Generate client and test live Postgres errors (CodeValidation, CodeUniqueViolation, CodeCheckViolation, CodeNotFound).
	if _, err := Generate(); err != nil {
		t.Fatal(err)
	}
	runConstraintClientTest(t, repo)
}

func runConstraintClientTest(t *testing.T, repo string) {
	t.Helper()
	goModData, err := os.ReadFile(filepath.Join(repo, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, "go.mod", strings.Replace(string(goModData), "module github.com/ArdaKoksall/quartz", "module example.test/constraints", 1))
	if data, err := os.ReadFile(filepath.Join(repo, "go.sum")); err == nil {
		writeTestFile(t, "go.sum", string(data))
	}
	writeTestFile(t, filepath.Join("quartzgen", "constraints_live_test.go"), `package quartzgen

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestLiveConstraintsAndErrors(t *testing.T) {
	ctx := t.Context()
	db, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	client := New(db)

	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	disc := int32(20)
	ev, err := client.Event.CreateOne(ctx, EventCreate{
		Slug:     "launch-day",
		Price:    100,
		Discount: &disc,
		StartAt:  t0,
		EndAt:    t0.Add(2 * time.Hour),
	})
	if err != nil {
		t.Fatalf("create valid event: %v", err)
	}

	// Go-side validation catches @minLen before hitting Postgres.
	if _, err := client.Event.CreateOne(ctx, EventCreate{
		Slug: "ab", Price: 100, StartAt: t0, EndAt: t0.Add(time.Hour),
	}); !IsCode(err, CodeValidation) {
		t.Fatalf("expected CodeValidation for short slug, got %v", err)
	}

	// Duplicate slug triggers PostgreSQL unique_violation -> CodeUniqueViolation.
	if _, err := client.Event.CreateOne(ctx, EventCreate{
		Slug: "launch-day", Price: 50, StartAt: t0, EndAt: t0.Add(time.Hour),
	}); !IsCode(err, CodeUniqueViolation) {
		t.Fatalf("expected CodeUniqueViolation, got %v", err)
	}

	// Partial UpdateOne lowering Price below stored Discount triggers PostgreSQL CHECK -> CodeCheckViolation.
	lowPrice := int32(10)
	if _, err := client.Event.UpdateOne(ctx, EventByID(ev.ID), EventUpdate{Price: &lowPrice}); !IsCode(err, CodeCheckViolation) {
		t.Fatalf("expected CodeCheckViolation on partial update violating @@check, got %v", err)
	}

	// Missing record -> CodeNotFound and still matches pgx.ErrNoRows.
	_, err = client.Event.FindOne(ctx, EventByID(999999))
	if !IsCode(err, CodeNotFound) || !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected CodeNotFound wrapping pgx.ErrNoRows, got %v", err)
	}
}
`)
	cmd := exec.Command(testGoBinary(), "test", "./quartzgen")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("live constraint client test failed: %v\n%s", err, output)
	}
}

func testGoBinary() string {
	if goBin, err := exec.LookPath("go"); err == nil {
		return goBin
	}
	if envGo := os.Getenv("QUARTZ_TEST_GO"); envGo != "" {
		return envGo
	}
	return "go"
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
	// Remove migration.quartz to verify ensureInitialMigration still succeeds when migration.sql exists.
	if err := os.Remove(filepath.Join(migrationsDir, initialMigrationDirName, migrationMetadataFile)); err != nil {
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
	if output, err := exec.CommandContext(t.Context(), testGoBinary(), "test", "./quartzgen").CombinedOutput(); err != nil {
		t.Fatalf("generated client test: %v\n%s", err, output)
	}
}

func runRichClientTest(t *testing.T, repo string) {
	t.Helper()
	for _, file := range []string{"go.mod", "go.sum"} {
		body, err := os.ReadFile(filepath.Join(repo, file))
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, file, string(body))
	}
	testSource := `package quartzgen

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestRichGeneratedClient(t *testing.T) {
	ctx := t.Context()
	db, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	client := New(db)

	if !RoleAdmin.Valid() || !RoleOwner.Valid() || Role("Nope").Valid() {
		t.Fatal("enum Valid() check failed")
	}

	meta := json.RawMessage(` + "`" + `{"plan":"pro"}` + "`" + `)
	avatar := []byte{0x89, 0x50, 0x4E, 0x47}
	acc, err := client.Account.CreateOne(ctx, AccountCreate{
		Email:  "alice@example.test",
		Meta:   &meta,
		Avatar: &avatar,
	})
	if err != nil {
		t.Fatalf("CreateOne: %v", err)
	}
	if acc.ID == "" || acc.Role != RoleMember || !acc.Active || (acc.Balance != "0" && acc.Balance != "0.00") || acc.LoginCount != 0 {
		t.Fatalf("unexpected defaults: %+v", acc)
	}
	exactPrice := "19.95"
	priced, err := client.Account.UpdateOne(ctx, AccountByID(acc.ID), AccountUpdate{Balance: &exactPrice})
	if err != nil || priced.Balance != "19.95" {
		t.Fatalf("exact decimal round-trip: %+v, %v", priced, err)
	}
	if acc.Meta == nil || string(*acc.Meta) != ` + "`" + `{"plan": "pro"}` + "`" + ` && string(*acc.Meta) != ` + "`" + `{"plan":"pro"}` + "`" + ` {
		t.Fatalf("unexpected jsonb: %v", acc.Meta)
	}
	if acc.Avatar == nil || !bytes.Equal(*acc.Avatar, avatar) {
		t.Fatalf("unexpected bytea: %v", acc.Avatar)
	}

	// CreateMany + Count + OrderBy + FindFirst.
	ownerRole := RoleOwner
	created, err := client.Account.CreateMany(ctx, []AccountCreate{
		{Email: "bob@example.test", Role: &ownerRole},
		{Email: "carol@example.test"},
	})
	if err != nil || len(created) != 2 {
		t.Fatalf("CreateMany: %v, %v", created, err)
	}
	total, err := client.Account.Count(ctx, AccountFilter{})
	if err != nil || total != 3 {
		t.Fatalf("Count = %d, %v", total, err)
	}
	descList, err := client.Account.FindMany(ctx, AccountFindMany{
		OrderBy: []AccountOrderBy{{Field: AccountFieldEmail, Direction: Desc}},
	})
	if err != nil || len(descList) != 3 || descList[0].Email != "carol@example.test" || descList[2].Email != "alice@example.test" {
		t.Fatalf("FindMany OrderBy Desc: %+v, %v", descList, err)
	}
	first, err := client.Account.FindFirst(ctx, AccountFindMany{
		Where: AccountFilter{Role: &ownerRole},
	})
	if err != nil || first.Email != "bob@example.test" {
		t.Fatalf("FindFirst: %+v, %v", first, err)
	}

	// Exists.
	exists, err := client.Account.Exists(ctx, AccountByEmail("alice@example.test"))
	if err != nil || !exists {
		t.Fatalf("Exists true: %v, %v", exists, err)
	}
	exists, err = client.Account.Exists(ctx, AccountByEmail("missing@example.test"))
	if err != nil || exists {
		t.Fatalf("Exists false: %v, %v", exists, err)
	}

	// UpsertOne (conflict update path and insert path).
	newLogins := int32(5)
	upserted, err := client.Account.UpsertOne(ctx, AccountKeyEmail,
		AccountCreate{Email: "alice@example.test"},
		AccountUpdate{LoginCount: &newLogins},
	)
	if err != nil || upserted.ID != acc.ID || upserted.LoginCount != 5 {
		t.Fatalf("UpsertOne update: %+v, %v", upserted, err)
	}
	upsertedNew, err := client.Account.UpsertOne(ctx, AccountKeyEmail,
		AccountCreate{Email: "dave@example.test"},
		AccountUpdate{LoginCount: &newLogins},
	)
	if err != nil || upsertedNew.Email != "dave@example.test" || upsertedNew.LoginCount != 0 {
		t.Fatalf("UpsertOne insert: %+v, %v", upsertedNew, err)
	}

	// UpdateMany.
	inactive := false
	memberRole := RoleMember
	updatedCount, err := client.Account.UpdateMany(ctx, AccountFilter{Role: &memberRole}, AccountUpdate{Active: &inactive})
	if err != nil || updatedCount != 3 {
		t.Fatalf("UpdateMany = %d, %v", updatedCount, err)
	}

	// ON DELETE CASCADE test via Session.
	sess, err := client.Session.CreateOne(ctx, SessionCreate{AccountId: acc.ID, Token: "tok-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Account.DeleteOne(ctx, AccountByID(acc.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Session.FindOne(ctx, SessionByID(sess.ID)); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected CASCADE delete of Session, got %v", err)
	}

	// WithTx rollback test.
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	txClient := client.WithTx(tx)
	if _, err := txClient.Account.CreateOne(ctx, AccountCreate{Email: "rollback@example.test"}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if exists, err := client.Account.Exists(ctx, AccountByEmail("rollback@example.test")); err != nil || exists {
		t.Fatalf("rolled-back row should not exist: %v, %v", exists, err)
	}

	// DeleteMany.
	deleted, err := client.Account.DeleteMany(ctx, AccountFilter{Role: &ownerRole})
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteMany = %d, %v", deleted, err)
	}
}
`
	writeTestFile(t, filepath.Join("quartzgen", "client_test.go"), testSource)
	if output, err := exec.CommandContext(t.Context(), testGoBinary(), "test", "-v", "./quartzgen").CombinedOutput(); err != nil {
		t.Fatalf("rich generated client test: %v\n%s", err, output)
	}
}
