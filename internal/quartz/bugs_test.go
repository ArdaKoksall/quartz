package quartz

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBugFixesConfigAndSchema(t *testing.T) {
	// Extended config.quartz options + comments + validation.
	cfg, err := parseWorkspaceConfig(`
		// Extended workspace config
		databaseUrl: env("CUSTOM_DB_URL")
		schema: "db/schema.quartz"
		migrations: "db/migrations"
		output: "internal/db/client.go"
		seed: "db/seed.sql"
	`)
	if err != nil {
		t.Fatalf("parseWorkspaceConfig valid: %v", err)
	}
	if cfg.DatabaseEnvKey != "CUSTOM_DB_URL" || cfg.SchemaPath != "db/schema.quartz" ||
		cfg.MigrationsDir != "db/migrations" || cfg.OutputPath != "internal/db/client.go" || cfg.SeedPath != "db/seed.sql" {
		t.Fatalf("unexpected parsed config: %+v", cfg)
	}
	for _, bad := range []string{
		`databaseUrl: env("DB") unknown: "x"`,
		"databaseUrl: env(\"DB\")\nunknown: \"x\"",
		"databaseUrl: env(\"DB\")\nseed: \"a\"\nseed: \"b\"",
		`databaseUrl: env("UNTERMINATED)`,
	} {
		if _, err := parseWorkspaceConfig(bad); err == nil {
			t.Errorf("expected invalid config to fail: %q", bad)
		}
	}

	// B1: Redundant single-column @@unique / @@index overlapping @id/@unique/@index rejected.
	for _, bad := range []string{
		`table U { Int id: @id @@unique(id) }`,
		`table U { String email: @unique @@unique(email) }`,
		`table U { String email: @index @@index(email) }`,
		`table U { String email: @unique @@index(email) }`,
	} {
		if _, err := parseSchema(strings.NewReader(bad)); err == nil {
			t.Errorf("expected duplicate single-column index/unique to fail: %s", bad)
		}
	}

	// B1: Standalone single-column @@unique(email) is valid and matches DB f.unique=true without error.
	doc, err := parseSchema(strings.NewReader(`table U { Int id: @id String email @@unique(email) }`))
	if err != nil {
		t.Fatalf("single-col @@unique should parse: %v", err)
	}
	tbl := doc.tables[0]
	emailCol := tbl.columns[1]
	dbField := databaseField{sqlType: "text", unique: true}
	if reason := dbField.mismatchReason(emailCol, tbl.isSingleColUnique(emailCol.name)); reason != "" {
		t.Fatalf("single-col @@unique mismatchReason = %q, want empty", reason)
	}

	// B7: Strict numeric / UUID / Json / Decimal defaults and bounds validation.
	for _, bad := range []string{
		`table T { Float x: @default(0x10) }`,
		`table T { Decimal d: @default(1_000) }`,
		`table T { Float x: @min(0x1p4) }`,
		`table T { Decimal d: @min(0x10) }`,
		`table T { Decimal d: @default("not-a-number") }`,
		`table T { UUID u: @default("not-a-uuid") }`,
		`table T { Json j: @default("{invalid") }`,
		`table T { UUID u @@check(u == "bad-uuid") }`,
		`table T { Json j @@check(j == "{bad") }`,
	} {
		if _, err := parseSchema(strings.NewReader(bad)); err == nil {
			t.Errorf("expected invalid literal schema to fail: %s", bad)
		}
	}

	// Valid UUID, Json, scientific notation defaults should parse cleanly.
	if _, err := parseSchema(strings.NewReader(`
		table T {
			UUID id: @id @default("550e8400-e29b-41d4-a716-446655440000")
			Json meta: @default("{\"a\":1,\"b\":2}")
			Float scale: @default(1.5e-3) @min(-1e2) @max(1e2)
			Decimal price: @default("-5.50")
		}
	`)); err != nil {
		t.Fatalf("valid defaults failed to parse: %v", err)
	}
}

func TestBugFixesPlannerAndNormalization(t *testing.T) {
	// B2: Parenthesized negative defaults.
	for _, tc := range []struct{ expr, want string }{
		{`('-5.5'::numeric)`, "-5.5"},
		{`('-1'::bigint)`, "-1"},
		{`((-1)::integer)`, "-1"},
		{`(-42)`, "-42"},
		{`('hello'::text)`, "hello"},
	} {
		if got := normalizePGNumericDefault(tc.expr); got != tc.want {
			t.Errorf("normalizePGNumericDefault(%q) = %q, want %q", tc.expr, got, tc.want)
		}
	}

	// B4: SERIAL / GENERATED ALWAYS AS IDENTITY compatibility with @default(autoinc()).
	autoCol := column{name: "id", typ: fieldTypes["Int"], autoInc: true}
	for _, f := range []databaseField{
		{sqlType: "integer", identity: "d"},
		{sqlType: "integer", identity: "a"},
		{sqlType: "integer", defaultExpr: `nextval('"User_id_seq"'::regclass)`},
	} {
		if !f.matchesDefault(autoCol) {
			t.Errorf("autoInc should match %+v", f)
		}
	}

	// B7: Json default canonical matching, UUID case-insensitive matching, Decimal rational matching.
	jsonCol := column{name: "meta", typ: fieldTypes["Json"], defaultVal: &defaultExpr{kind: defaultString, value: `{"b":2,"a":1}`}}
	if !(databaseField{sqlType: "jsonb", defaultExpr: `'{"a": 1, "b": 2}'::jsonb`}).matchesDefault(jsonCol) {
		t.Error("Json default should match canonically across key order/whitespace")
	}
	uuidCol := column{name: "id", typ: fieldTypes["UUID"], defaultVal: &defaultExpr{kind: defaultString, value: "550E8400-E29B-41D4-A716-446655440000"}}
	if !(databaseField{sqlType: "uuid", defaultExpr: `'550e8400-e29b-41d4-a716-446655440000'::uuid`}).matchesDefault(uuidCol) {
		t.Error("UUID default should match case-insensitively")
	}
	decCol := column{name: "balance", typ: fieldTypes["Decimal"], defaultVal: &defaultExpr{kind: defaultString, value: "-5.50"}}
	if !(databaseField{sqlType: "numeric", defaultExpr: `('-5.5'::numeric)`}).matchesDefault(decCol) {
		t.Error("Decimal default should match parenthesized negative numeric")
	}

	// B5: Detect enum value added and used as @default or @@check in the same migration.
	enumDoc, err := parseSchema(strings.NewReader(`
		enum Role { Admin Member Owner }
		table User { Int id: @id Role role: @default(Owner) }
	`))
	if err != nil {
		t.Fatal(err)
	}
	state := databaseState{
		enums:  map[string][]string{"Role": {"Admin", "Member"}},
		tables: map[string]map[string]databaseField{"User": {"id": {sqlType: "integer", primaryKey: true, unique: true}}},
	}
	if _, err := planAdditions(enumDoc, state); err == nil || !strings.Contains(err.Error(), "ALTER TYPE ADD VALUE") {
		t.Fatalf("expected SQLSTATE 55P04 prevention error, got %v", err)
	}

	// B6: Preserve custom chk_* constraints not matching Quartz's naming convention.
	if isQuartzManagedCheck("User", "chk_email_lowercase") {
		t.Error("custom chk_email_lowercase must not be classified as Quartz-managed")
	}
	if isQuartzManagedCheck("User", "chk_User_custom_business_rule") {
		t.Error("custom chk_User_custom_business_rule must not be classified as Quartz-managed")
	}
	if !isQuartzManagedCheck("User", "chk_User_email_maxLen") {
		t.Error("chk_User_email_maxLen should be classified as Quartz-managed")
	}
	if !isQuartzManagedCheck("Event", "chk_Event_startAt_endAt_1a2b3c4d") {
		t.Error("table @@check hash name should be classified as Quartz-managed")
	}

	// B8: Schema-qualified enum cast in CHECK constraint normalization & introspection.
	enums := map[string]enumDef{"Role": {name: "Role", values: []string{"Admin", "Member"}}}
	cols := []column{
		{name: "role", typ: fieldType{name: "Role", sql: `"Role"`, goType: "Role", isEnum: true}},
		{name: "note", typ: fieldTypes["String"], nullable: true},
		{name: "age", typ: fieldTypes["Int"]},
	}
	_, _, tchk, ok := introspectPGCheck(`CHECK (((role = 'Admin'::public."Role") OR (note IS NOT NULL)))`, cols, enums)
	if !ok || tchk == nil || tchk.expr.quartzExpr() != "role == Admin || note != null" {
		t.Fatalf("schema-qualified enum cast check failed: ok=%v tchk=%+v", ok, tchk)
	}

	// B9: Float bound on Int column must NOT emit invalid @min(0.5) field check.
	if _, fc, _, ok := introspectPGCheck(`CHECK ((age >= 0.5))`, cols, enums); ok && fc != nil {
		t.Fatalf("should not map float bound on Int to @min: %+v", fc)
	}

	// B13: stripSQLComments handles --, nested /* */, quotes, and dollar quotes.
	if strings.TrimSpace(stripSQLComments("-- comment\n/* nested /* block */ comment */\n")) != "" {
		t.Error("comment-only SQL should strip to empty")
	}
	if kept := strings.TrimSpace(stripSQLComments("SELECT '-- not a comment', $$/* still string */$$;")); !strings.Contains(kept, "-- not a comment") || !strings.Contains(kept, "/* still string */") {
		t.Errorf("stripSQLComments corrupted string literals: %q", kept)
	}

	// B14: formatPreservingComments handles /* comment */ } properly.
	formatted := formatPreservingComments("table User {\n  Int id: @id\n/* end */ }\n")
	if !strings.HasSuffix(formatted, "\n/* end */ }\n") {
		t.Fatalf("block comment before closing brace mis-indented:\n%s", formatted)
	}

	// B15: allowedPanelHost case-insensitivity and port 80 support.
	if !allowedPanelHost("LOCALHOST:5556", "127.0.0.1:5556") {
		t.Error("expected case-insensitive localhost Host header to be accepted")
	}
	if !allowedPanelHost("localhost", "127.0.0.1:80") {
		t.Error("expected bare localhost on port 80 to be accepted")
	}
	if allowedPanelHost("evil.com:5556", "127.0.0.1:5556") {
		t.Error("expected untrusted host to be rejected")
	}
}

func TestBugFixesCodegenCollisionsAndNewClientFeaturesOffline(t *testing.T) {
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if err := Scaffold(); err != nil {
		t.Fatal(err)
	}

	// B3: Reserved Client method WithTx and struct method Validate must be rejected offline.
	writeTestFile(t, schemaPath, "table WithTx { Int id: @id }")
	if err := Validate(); err == nil || !strings.Contains(err.Error(), "WithTx") {
		t.Fatalf("expected WithTx collision error, got %v", err)
	}
	writeTestFile(t, schemaPath, "table User { Int id: @id String validate }")
	if err := Validate(); err == nil || !strings.Contains(err.Error(), "Validate") {
		t.Fatalf("expected Validate field collision error, got %v", err)
	}

	// B3 + B10 + B11 + B12 + composite @@unique + rich filters + zero-column table compilation test!
	writeTestFile(t, schemaPath, `
		table Foo {
			Int id: @id @default(autoinc())
			String barBaz: @pattern("^[a-z]+$")
			UUID refA
			UUID refB
			Json docA
			Json docB
			String? tag
			Int orgId
			String slug

			@@unique(orgId, slug)
			@@check(refA != refB)
			@@check(docA == docB)
		}

		table FooBar {
			Int id: @id @default(autoinc())
			String baz: @pattern("^[0-9]+$")
		}

		table Empty {}
	`)
	if _, err := Generate(); err != nil {
		t.Fatalf("Generate failed on colliding pattern names + composite unique + JSON/UUID checks: %v", err)
	}

	goModData, err := os.ReadFile(filepath.Join(repo, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, "go.mod", strings.Replace(string(goModData), "module github.com/ArdaKoksall/quartz", "module example.test/bugfixes", 1))
	if data, err := os.ReadFile(filepath.Join(repo, "go.sum")); err == nil {
		writeTestFile(t, "go.sum", string(data))
	}

	writeTestFile(t, filepath.Join("quartzgen", "bugfixes_test.go"), `package quartzgen

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type spyDB struct {
	queries []string
	args    [][]any
}

type errRow struct{}
func (errRow) Scan(...any) error { return pgx.ErrNoRows }

func (s *spyDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	s.queries = append(s.queries, sql)
	s.args = append(s.args, args)
	return pgconn.CommandTag{}, nil
}
func (s *spyDB) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	s.queries = append(s.queries, sql)
	s.args = append(s.args, args)
	return nil, pgx.ErrNoRows
}
func (s *spyDB) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	s.queries = append(s.queries, sql)
	s.args = append(s.args, args)
	return errRow{}
}

func TestBugFixClientBehaviors(t *testing.T) {
	ctx := t.Context()
	db := &spyDB{}
	client := New(db)
	if client.DB() != db {
		t.Fatal("client.DB() should return underlying DB")
	}

	// B12: Case-insensitive UUID check and semantic JSON equality check.
	sameUUIDLower := "550e8400-e29b-41d4-a716-446655440000"
	sameUUIDUpper := "550E8400-E29B-41D4-A716-446655440000"
	otherUUID := "660e8400-e29b-41d4-a716-446655440000"
	badUUID := FooCreate{
		BarBaz: "abc",
		RefA:   sameUUIDLower,
		RefB:   sameUUIDUpper,
		DocA:   json.RawMessage(`+"`"+`{"a":1,"b":2}`+"`"+`),
		DocB:   json.RawMessage(`+"`"+`{"b": 2, "a": 1}`+"`"+`),
		OrgId:  1,
		Slug:   "s1",
	}
	if err := badUUID.Validate(); !IsCode(err, CodeValidation) {
		t.Fatalf("expected case-insensitive UUID inequality check to fail, got %v", err)
	}
	good := badUUID
	good.RefB = otherUUID
	if err := good.Validate(); err != nil {
		t.Fatalf("expected semantic JSON equality + distinct UUIDs to pass, got %v", err)
	}

	// B10: CreateMany pre-validates ALL items before running SQL on item 0.
	badSecond := good
	badSecond.BarBaz = "INVALID123"
	if _, err := client.Foo.CreateMany(ctx, []FooCreate{good, badSecond}); !IsCode(err, CodeValidation) {
		t.Fatalf("expected CodeValidation on CreateMany, got %v", err)
	}
	if len(db.queries) != 0 {
		t.Fatalf("CreateMany should not hit DB when a later item fails validation; queries=%d", len(db.queries))
	}

	// B11: Nullable filter emits IS NULL for nil and = $1 for non-nil (index-friendly).
	_, _ = client.Foo.DeleteMany(ctx, FooFilter{Tag: Set[*string](nil)})
	if !strings.Contains(db.queries[0], "\"tag\" IS NULL") {
		t.Fatalf("expected IS NULL in nullable nil filter, got: %s", db.queries[0])
	}
	val := "news"
	_, _ = client.Foo.DeleteMany(ctx, FooFilter{Tag: Set(&val)})
	if !strings.Contains(db.queries[1], "\"tag\" = $1") {
		t.Fatalf("expected = $1 in nullable non-nil filter, got: %s", db.queries[1])
	}

	// Composite @@unique selector generates multi-column WHERE and ON CONFLICT.
	_, _ = client.Foo.FindOne(ctx, FooByOrgIdAndSlug(7, "launch"))
	if !strings.Contains(db.queries[2], "\"orgId\" = $1 AND \"slug\" = $2") {
		t.Fatalf("composite FindOne SQL = %s", db.queries[2])
	}
	newSlug := "launch-2"
	_, _ = client.Foo.UpsertOne(ctx, FooKeyOrgIdAndSlug, good, FooUpdate{Slug: &newSlug})
	if !strings.Contains(db.queries[3], "ON CONFLICT (\"orgId\", \"slug\") DO UPDATE SET") {
		t.Fatalf("composite UpsertOne SQL = %s", db.queries[3])
	}

	// Rich filter conditions SQL generation.
	_, _ = client.Foo.DeleteMany(ctx, FooWhere(
		FooFieldOrgId.Gte(10),
		FooFieldSlug.Contains("100%_ok"),
		FooOr(FooFieldTag.IsNull(), FooFieldOrgId.In(1, 2)),
	))
	q := db.queries[4]
	if !strings.Contains(q, "\"orgId\" >= $1") || !strings.Contains(q, "LIKE $2 ESCAPE '\\'") || !strings.Contains(q, "IN ($3, $4)") {
		t.Fatalf("unexpected rich filter SQL: %s", q)
	}
	if db.args[4][1] != "%100\\%\\_ok%" {
		t.Fatalf("LIKE escaping failed: got %v", db.args[4][1])
	}
}
`)
	cmd := exec.Command(testGoBinary(), "test", "-v", "./quartzgen")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bugfixes offline client tests failed: %v\n%s", err, output)
	}
}
