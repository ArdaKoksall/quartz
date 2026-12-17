package quartz

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresDBLifecycleAndMigrateCommands(t *testing.T) {
	ctx, _, dbName := testDatabase(t)
	t.Chdir(t.TempDir())
	t.Setenv("QUARTZ_MIGRATION_AUTHOR", "Quartz tests")

	if err := Scaffold(); err != nil {
		t.Fatal(err)
	}

	// 1. db create (idempotent) + db drop (force & missing).
	createdDB, created, err := CreateDatabase(ctx)
	if err != nil || !created || createdDB != dbName {
		t.Fatalf("CreateDatabase first: db=%q created=%v err=%v", createdDB, created, err)
	}
	if _, createdAgain, err := CreateDatabase(ctx); err != nil || createdAgain {
		t.Fatalf("CreateDatabase second: created=%v err=%v", createdAgain, err)
	}

	// Open an active connection to test --force dropping active sessions!
	activeConn, err := Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Dropping without --force should fail with active connections message.
	if _, _, err := DropDatabase(ctx, false); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("expected DropDatabase(force=false) to fail with active connection, got %v", err)
	}
	// Dropping with --force succeeds cleanly.
	droppedDB, dropped, err := DropDatabase(ctx, true)
	_ = activeConn.Close(context.Background())
	if err != nil || !dropped || droppedDB != dbName {
		t.Fatalf("DropDatabase(force=true): db=%q dropped=%v err=%v", droppedDB, dropped, err)
	}
	if _, droppedAgain, err := DropDatabase(ctx, true); err != nil || droppedAgain {
		t.Fatalf("DropDatabase when absent: dropped=%v err=%v", droppedAgain, err)
	}

	// 2. db push (dry-run + apply + accept-data-loss).
	writeTestFile(t, schemaPath, `
		table User {
			Int id: @id @default(autoinc())
			String email: @unique
		}
	`)
	dryPush, err := PushSchema(ctx, PushOptions{DryRun: true})
	if err != nil || !strings.Contains(dryPush, `CREATE TABLE`) {
		t.Fatalf("PushSchema dry-run: sql=%q err=%v", dryPush, err)
	}
	pushedSQL, err := PushSchema(ctx, PushOptions{})
	if err != nil || pushedSQL == "" {
		t.Fatalf("PushSchema apply: sql=%q err=%v", pushedSQL, err)
	}
	if secondPush, err := PushSchema(ctx, PushOptions{}); err != nil || secondPush != "" {
		t.Fatalf("PushSchema idempotent: sql=%q err=%v", secondPush, err)
	}

	// 3. db reset --hard with seed.sql + generate.
	writeTestFile(t, "quartz/seed.sql", `INSERT INTO "User" ("email") VALUES ('seed@example.test');`+"\n")
	resetRes, err := ResetDatabase(ctx, ResetOptions{Hard: true, Force: true})
	if err != nil {
		t.Fatalf("ResetDatabase --hard: %v", err)
	}
	if !resetRes.Seeded || resetRes.AppliedMigrations != 1 || resetRes.GeneratedPath == "" {
		t.Fatalf("unexpected hard reset result: %+v", resetRes)
	}

	// Verify seed ran.
	conn, err := Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM "User"`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected 1 seeded user, got %d, %v", count, err)
	}
	_ = conn.Close(context.Background())

	// 4. db truncate clears rows and resets identity.
	truncated, err := TruncateTables(ctx, nil)
	if err != nil || len(truncated) != 1 || truncated[0] != "User" {
		t.Fatalf("TruncateTables: %v, %v", truncated, err)
	}
	if _, err := SeedDatabase(ctx, ""); err != nil {
		t.Fatalf("SeedDatabase: %v", err)
	}

	// 5. db exec (transactional).
	if err := ExecSQL(ctx, `INSERT INTO "User" ("email") VALUES ('exec@example.test');`, false); err != nil {
		t.Fatalf("ExecSQL: %v", err)
	}

	// 6. migrate dev: edit schema, single command plans + applies + regenerates!
	writeTestFile(t, schemaPath, `
		table User {
			Int id: @id @default(autoinc())
			String email: @unique
			String? bio
		}
	`)
	devRes, err := MigrateDev(ctx, MigrateDevOptions{Name: "add_bio"})
	if err != nil || !strings.Contains(devRes.PlannedPath, "1_add_bio") || devRes.GeneratedPath == "" {
		t.Fatalf("MigrateDev: %+v, %v", devRes, err)
	}

	// 7. migrate diff (no drift) -> edit schema -> migrate diff (drift detected) -> plan --allow-destructive!
	diff, err := DiffSchema(ctx)
	if err != nil || diff.HasDrift() {
		t.Fatalf("expected no drift after migrate dev: %+v, %v", diff, err)
	}
	writeTestFile(t, schemaPath, `
		table User {
			Int id: @id @default(autoinc())
			String email: @unique
		}
	`)
	diff, err = DiffSchema(ctx)
	if err != nil || !diff.HasDrift() || !strings.Contains(diff.PlannedSQL, `DROP COLUMN "bio"`) {
		t.Fatalf("expected bio removal drift: %+v, %v", diff, err)
	}
	destrPath, err := PlanMigrationWithOptions(ctx, PlanOptions{Name: "drop_bio", AllowDestructive: true})
	if err != nil || !strings.Contains(destrPath, "2_drop_bio") {
		t.Fatalf("PlanMigrationWithOptions destructive: %q, %v", destrPath, err)
	}
	if err := Migrate(ctx, false); err != nil {
		t.Fatalf("apply destructive migration: %v", err)
	}

	// 8. migrate new --with-down + apply + migrate down rollback!
	downMigPath, err := NewMigrationWithDown(ctx, "temp_table", true)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, downMigPath, `CREATE TABLE "TempNote" ("id" integer PRIMARY KEY);`+"\n")
	writeTestFile(t, filepath.Join(filepath.Dir(downMigPath), migrationDownSQLFile), `DROP TABLE "TempNote";`+"\n")
	if err := Migrate(ctx, false); err != nil {
		t.Fatalf("apply temp_table: %v", err)
	}
	rolled, err := RollbackMigrations(ctx, 1)
	if err != nil || len(rolled) != 1 || rolled[0] != "3_temp_table" {
		t.Fatalf("RollbackMigrations: %v, %v", rolled, err)
	}

	// 9. migrate resolve --applied / --unapply + migrate verify.
	if err := ResolveMigration(ctx, "3_temp_table", false); err != nil {
		t.Fatalf("ResolveMigration --applied: %v", err)
	}
	if err := ResolveMigration(ctx, "3_temp_table", true); err != nil {
		t.Fatalf("ResolveMigration --unapply: %v", err)
	}
	// Remove 3_temp_table directory so verify sees 3 applied, 0 pending.
	if err := os.RemoveAll(filepath.Dir(downMigPath)); err != nil {
		t.Fatal(err)
	}
	ver, err := VerifyMigrations(ctx, false)
	if err != nil || !ver.CheckedDB || ver.AppliedCount != 3 || ver.PendingCount != 0 {
		t.Fatalf("VerifyMigrations: %+v, %v", ver, err)
	}

	// 10. db reset --schema-only works in place without dropping the database!
	schemaReset, err := ResetDatabase(ctx, ResetOptions{SchemaOnly: true, Force: true, SkipSeed: true})
	if err != nil || schemaReset.AppliedMigrations != 3 {
		t.Fatalf("ResetDatabase --schema-only: %+v, %v", schemaReset, err)
	}

	// 11. doctor reports healthy workspace!
	if _, err := Generate(); err != nil {
		t.Fatal(err)
	}
	docReport := Doctor(ctx)
	if docReport.HasFailures() {
		t.Fatalf("Doctor reported failures on healthy workspace: %+v", docReport.Checks)
	}

	// 12. Hard reset collapses all 3 migrations back into a single fresh 0_init!
	hardRes, err := ResetDatabase(ctx, ResetOptions{Hard: true, Force: true, SkipSeed: true})
	if err != nil || hardRes.RemovedMigrations != 3 || hardRes.AppliedMigrations != 1 {
		t.Fatalf("second hard reset: %+v, %v", hardRes, err)
	}
}

func TestPostgresBugFixesAndClientV04EndToEnd(t *testing.T) {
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

	// Schema exercising B1 (single-col @@unique), B2/B7 (negative decimal, JSON, UUID defaults),
	// composite @@unique, enums, and custom chk_* preservation.
	writeTestFile(t, schemaPath, `
		enum Status {
			Draft
			Active
		}

		table Member {
			UUID id: @id @default("550E8400-E29B-41D4-A716-446655440000")
			Int orgId
			String slug
			String email
			Int score: @default(0)
			Decimal balance: @default("-5.50")
			Json prefs: @default("{\"b\":2,\"a\":1}")
			Status status: @default(Draft)
			String? tag

			@@unique(email)
			@@unique(orgId, slug)
		}
	`)
	if _, err := Init(ctx); err != nil {
		t.Fatal(err)
	}
	// Immediately after init, dry-run must be empty (B1, B2, B7 all verified against real Postgres 17!).
	if drySQL, err := PlanMigrationDryRun(ctx); err != nil || drySQL != "" {
		t.Fatalf("expected empty dry-run after init, got sql=%q err=%v", drySQL, err)
	}

	// Add a custom manual CHECK constraint starting with chk_ (Bug B6) + a SERIAL table (Bug B4).
	conn, err := Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `ALTER TABLE "Member" ADD CONSTRAINT "chk_email_has_at" CHECK (position('@' in "email") > 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `CREATE TABLE "LegacySeq" ("id" SERIAL PRIMARY KEY, "label" text NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close(context.Background())

	// B6: planAdditions must NOT drop custom chk_email_has_at!
	if drySQL, err := PlanMigrationDryRun(ctx); err != nil || drySQL != "" {
		t.Fatalf("custom chk_ constraint should not be dropped: sql=%q err=%v", drySQL, err)
	}

	// B4: Introspect SERIAL table and verify dry-run plan reports NO mismatch!
	intro, err := Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteIntrospectedSchema(intro.Schema); err != nil {
		t.Fatal(err)
	}
	if drySQL, err := PlanMigrationDryRun(ctx); err != nil || drySQL != "" {
		t.Fatalf("introspected SERIAL table should plan cleanly without mismatch: sql=%q err=%v\nschema:\n%s", drySQL, err, intro.Schema)
	}

	// B5: Two pending migrations in ONE `Migrate` batch — migration 1 adds enum value, migration 2 uses it!
	m1, err := NewMigration(ctx, "add_archived_enum")
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, m1, `ALTER TYPE "Status" ADD VALUE IF NOT EXISTS 'Archived';`+"\n")
	m2, err := NewMigration(ctx, "use_archived_default")
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, m2, `ALTER TABLE "Member" ALTER COLUMN "status" SET DEFAULT 'Archived';`+"\n")
	if err := Migrate(ctx, false); err != nil {
		t.Fatalf("multi-migration enum ADD VALUE + default failed (Bug B5): %v", err)
	}

	// Restore clean schema for client v0.4 live test.
	writeTestFile(t, schemaPath, `
		enum Status {
			Draft
			Active
			Archived
		}

		table Member {
			UUID id: @id @default(uuid())
			Int orgId
			String slug
			String email: @unique
			Int score: @default(0)
			Status status: @default(Archived)
			String? tag

			@@unique(orgId, slug)
		}
	`)
	if _, err := ResetDatabase(ctx, ResetOptions{Hard: true, Force: true, SkipSeed: true}); err != nil {
		t.Fatal(err)
	}

	// Run generated client v0.4 live test (composite @@unique, rich filters, CreateManySkipDuplicates, Transaction).
	goModData, err := os.ReadFile(filepath.Join(repo, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, "go.mod", strings.Replace(string(goModData), "module github.com/ArdaKoksall/quartz", "module example.test/v04", 1))
	if data, err := os.ReadFile(filepath.Join(repo, "go.sum")); err == nil {
		writeTestFile(t, "go.sum", string(data))
	}
	writeTestFile(t, filepath.Join("quartzgen", "v04_live_test.go"), `package quartzgen

import (
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
)

func ptr[T any](v T) *T { return &v }

func TestV04ClientLive(t *testing.T) {
	ctx := t.Context()
	db, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	client := New(db)

	// CreateManySkipDuplicates skips duplicate email cleanly.
	created, err := client.Member.CreateManySkipDuplicates(ctx, []MemberCreate{
		{OrgId: 1, Slug: "alice", Email: "alice@example.test", Score: ptr(int32(10)), Tag: ptr("vip")},
		{OrgId: 1, Slug: "alice-dup", Email: "alice@example.test", Score: ptr(int32(99))},
		{OrgId: 1, Slug: "bob", Email: "bob@example.test", Score: ptr(int32(25))},
		{OrgId: 2, Slug: "carol", Email: "carol@example.test", Score: ptr(int32(40)), Tag: ptr("team")},
	})
	if err != nil || len(created) != 3 {
		t.Fatalf("CreateManySkipDuplicates: len=%d err=%v", len(created), err)
	}

	// Composite @@unique FindOne, Exists, UpdateOne, UpsertOne, DeleteOne.
	found, err := client.Member.FindOne(ctx, MemberByOrgIdAndSlug(1, "alice"))
	if err != nil || found.Email != "alice@example.test" {
		t.Fatalf("composite FindOne: %+v, %v", found, err)
	}
	if ok, err := client.Member.Exists(ctx, MemberByOrgIdAndSlug(1, "bob")); err != nil || !ok {
		t.Fatalf("composite Exists: %v, %v", ok, err)
	}
	updated, err := client.Member.UpdateOne(ctx, MemberByOrgIdAndSlug(1, "bob"), MemberUpdate{Score: ptr(int32(30))})
	if err != nil || updated.Score != 30 {
		t.Fatalf("composite UpdateOne: %+v, %v", updated, err)
	}
	upserted, err := client.Member.UpsertOne(ctx, MemberKeyOrgIdAndSlug,
		MemberCreate{OrgId: 1, Slug: "bob", Email: "bob@example.test"},
		MemberUpdate{Score: ptr(int32(35))},
	)
	if err != nil || upserted.Score != 35 {
		t.Fatalf("composite UpsertOne: %+v, %v", upserted, err)
	}

	// Rich filters: Gte, Contains, IsNull, In, Or, Not.
	high, err := client.Member.FindMany(ctx, MemberFindMany{
		Where: MemberWhere(
			MemberFieldScore.Gte(30),
			MemberFieldEmail.EndsWith("@example.test"),
		),
		OrderBy: []MemberOrderBy{{Field: MemberFieldScore, Direction: Desc}},
	})
	if err != nil || len(high) != 2 || high[0].Slug != "carol" || high[1].Slug != "bob" {
		t.Fatalf("rich filter Gte+EndsWith: %+v, %v", high, err)
	}
	nullTagCount, err := client.Member.Count(ctx, MemberWhere(MemberFieldTag.IsNull()))
	if err != nil || nullTagCount != 1 {
		t.Fatalf("IsNull count = %d, %v", nullTagCount, err)
	}
	orList, err := client.Member.FindMany(ctx, MemberFindMany{
		Where: MemberWhere(MemberOr(
			MemberFieldSlug.Eq("alice"),
			MemberFieldOrgId.In(2),
		)),
	})
	if err != nil || len(orList) != 2 {
		t.Fatalf("Or+In list = %+v, %v", orList, err)
	}

	// Transaction helper: rollback on error, commit on nil.
	sentinel := errors.New("abort tx")
	err = Transaction(ctx, db, func(tx *Client) error {
		if _, err := tx.Member.CreateOne(ctx, MemberCreate{OrgId: 9, Slug: "ghost", Email: "ghost@example.test"}); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error, got %v", err)
	}
	if exists, err := client.Member.Exists(ctx, MemberByOrgIdAndSlug(9, "ghost")); err != nil || exists {
		t.Fatalf("rolled-back tx row should not exist: %v, %v", exists, err)
	}
	if _, err := client.Member.DeleteOne(ctx, MemberByOrgIdAndSlug(2, "carol")); err != nil {
		t.Fatalf("composite DeleteOne: %v", err)
	}
}
`)
	if output, err := exec.CommandContext(t.Context(), testGoBinary(), "test", "-v", "./quartzgen").CombinedOutput(); err != nil {
		t.Fatalf("v0.4 live client test failed: %v\n%s", err, output)
	}

	// Verify upgraded Quartz Panel endpoints: /api/schema, /api/query (read-only), /api/tables/{id}/export!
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

	// /api/schema lists Status enum.
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:5556/api/schema", nil)
	req.Host = "127.0.0.1:5556"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"Status"`) {
		t.Fatalf("/api/schema: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// POST /api/query executes read-only SELECT cleanly.
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:5556/api/query", bytes.NewBufferString(`{"sql":"SELECT \"slug\", \"score\" FROM \"Member\" ORDER BY \"score\" DESC"}`))
	req.Host = "127.0.0.1:5556"
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/query SELECT: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var qResp panelQueryResult
	if err := json.Unmarshal(rec.Body.Bytes(), &qResp); err != nil || qResp.RowCount != 2 {
		t.Fatalf("unexpected /api/query response: %+v, err=%v", qResp, err)
	}

	// POST /api/query MUST reject write statements!
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:5556/api/query", bytes.NewBufferString(`{"sql":"DELETE FROM \"Member\""}`))
	req.Host = "127.0.0.1:5556"
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("/api/query write should return 400 read-only error, got %d: %s", rec.Code, rec.Body.String())
	}

	// /api/tables/{id}/export CSV + JSON.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:5556/api/tables", nil)
	req.Host = "127.0.0.1:5556"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var tablesResp struct {
		Tables []panelRelation `json:"tables"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &tablesResp)
	var memberID uint32
	for _, rel := range tablesResp.Tables {
		if rel.Name == "Member" {
			memberID = rel.ID
		}
	}
	if memberID == 0 {
		t.Fatal("Member table not found in /api/tables")
	}
	for _, format := range []string{"csv", "json"} {
		req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:5556/api/tables/%d/export?format=%s", memberID, format), nil)
		req.Host = "127.0.0.1:5556"
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "alice@example.test") {
			t.Fatalf("/api/tables export %s: status=%d body=%s", format, rec.Code, rec.Body.String())
		}
	}
}
