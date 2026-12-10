package quartz

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestConstraintSchemaParsingAndSQL(t *testing.T) {
	doc, err := parseSchema(strings.NewReader(`
		enum Status {
			Draft
			Published
		}

		table Event {
			Int id: @id @default(autoinc())
			String slug: @unique @minLen(3) @maxLen(40) @pattern("^[a-z0-9-]+$")
			String? bio: @maxLen(200)
			Bytes? payload: @minLen(1) @maxLen(1024)
			Int price: @positive
			Int? discount: @nonNegative @max(1000)
			BigInt debt: @negative @min(-100000)
			Float rating: @min(0.5) @max(5.0)
			Decimal balance: @nonNegative @default("0.00")
			Status status: @default(Draft)
			DateTime startAt
			DateTime endAt
			DateTime? publishedAt

			@@check(endAt > startAt)
			@@check(discount == null || discount <= price)
			@@check(status == Draft || publishedAt != null)
		}
	`))
	if err != nil {
		t.Fatal(err)
	}
	sql := initialSQL(doc)
	for _, want := range []string{
		`CONSTRAINT "chk_Event_slug_minLen" CHECK (char_length("slug") >= 3)`,
		`CONSTRAINT "chk_Event_slug_maxLen" CHECK (char_length("slug") <= 40)`,
		`CONSTRAINT "chk_Event_slug_pattern" CHECK ("slug" ~ '^[a-z0-9-]+$')`,
		`CONSTRAINT "chk_Event_bio_maxLen" CHECK (char_length("bio") <= 200)`,
		`CONSTRAINT "chk_Event_payload_minLen" CHECK (octet_length("payload") >= 1)`,
		`CONSTRAINT "chk_Event_payload_maxLen" CHECK (octet_length("payload") <= 1024)`,
		`CONSTRAINT "chk_Event_price_positive" CHECK ("price" > 0)`,
		`CONSTRAINT "chk_Event_discount_nonNegative" CHECK ("discount" >= 0)`,
		`CONSTRAINT "chk_Event_discount_max" CHECK ("discount" <= 1000)`,
		`CONSTRAINT "chk_Event_debt_negative" CHECK ("debt" < 0)`,
		`CONSTRAINT "chk_Event_debt_min" CHECK ("debt" >= -100000)`,
		`CONSTRAINT "chk_Event_rating_min" CHECK ("rating" >= 0.5)`,
		`CONSTRAINT "chk_Event_rating_max" CHECK ("rating" <= 5.0)`,
		`CONSTRAINT "chk_Event_balance_nonNegative" CHECK ("balance" >= 0)`,
		`CHECK ("endAt" > "startAt")`,
		`CHECK ("discount" IS NULL OR "discount" <= "price")`,
		`CHECK ("status" = 'Draft' OR "publishedAt" IS NOT NULL)`,
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("missing %q in initial SQL:\n%s", want, sql)
		}
	}
}

func TestInvalidConstraintsRejected(t *testing.T) {
	cases := []string{
		// Wrong field types
		`table T { Int x: @minLen(1) }`,
		`table T { Int x: @maxLen(5) }`,
		`table T { Bytes b: @pattern("abc") }`,
		`table T { String s: @positive }`,
		`table T { String s: @negative }`,
		`table T { String s: @nonNegative }`,
		`table T { String s: @min(1) }`,
		`table T { String s: @max(5) }`,
		`table T { Boolean b: @positive }`,
		// Invalid arguments
		`table T { String s: @minLen(-1) }`,
		`table T { String s: @maxLen(-2) }`,
		`table T { String s: @minLen("abc") }`,
		`table T { String s: @pattern("[invalid") }`,
		`table T { Int x: @min(1.5) }`,
		`table T { Int x: @max(999999999999999) }`,
		// Contradictory bounds
		`table T { String s: @minLen(10) @maxLen(5) }`,
		`table T { Int x: @min(10) @max(5) }`,
		`table T { Int x: @positive @negative }`,
		`table T { Int x: @negative @nonNegative }`,
		`table T { Int x: @positive @max(0) }`,
		`table T { Int x: @positive @max(-1) }`,
		`table T { Int x: @nonNegative @max(-1) }`,
		`table T { Int x: @negative @min(0) }`,
		`table T { Int x: @negative @min(1) }`,
		// Defaults violating constraints
		`table T { String s: @minLen(5) @default("hi") }`,
		`table T { String s: @maxLen(2) @default("hello") }`,
		`table T { String s: @pattern("^[0-9]+$") @default("abc") }`,
		`table T { Int x: @positive @default(0) }`,
		`table T { Int x: @negative @default(0) }`,
		`table T { Int x: @nonNegative @default(-1) }`,
		`table T { Int x: @min(10) @default(5) }`,
		`table T { Int x: @max(10) @default(15) }`,
		`table T { Decimal d: @positive @default("-1.00") }`,
		// Invalid @@check expressions
		`table T { Int a @@check(1 < 2) }`,
		`table T { Int a @@check(missing > 0) }`,
		`table T { Int a @@check(a = 1) }`,
		`table T { Int a @@check(a == null) }`,
		`table T { Int? a @@check(a > null) }`,
		`table T { Int a String b @@check(a > b) }`,
		`table T { Boolean a @@check(a > true) }`,
		`table T { DateTime a @@check(a > 5) }`,
		`table T { Int a Int b @@check(a > b) @@check(a > b) }`,
		`enum Role { Admin } table T { Role r @@check(r == Guest) }`,
	}
	for _, input := range cases {
		if _, err := parseSchema(strings.NewReader(input)); err == nil {
			t.Errorf("accepted invalid constraint schema: %s", input)
		}
	}
}

func TestConstraintIdentifierLimit(t *testing.T) {
	name := checkConstraintName("VeryLongTableNameForTestingPostgreSQLIdentifierLimits", "veryLongColumnNameForConstraints", checkNonNegative)
	if len(name) > 63 {
		t.Fatalf("check constraint name exceeds 63 bytes: len=%d %q", len(name), name)
	}
	doc, err := parseSchema(strings.NewReader(`table VeryLongTableNameForTestingPostgreSQLIdentifierLimits { Int veryLongFirstField Int veryLongSecondField @@check(veryLongFirstField > veryLongSecondField) }`))
	if err != nil {
		t.Fatal(err)
	}
	tname := tableCheckConstraintName(doc.tables[0].name, doc.tables[0].checks[0])
	if len(tname) > 63 {
		t.Fatalf("table check name exceeds 63 bytes: len=%d %q", len(tname), tname)
	}
}

func TestFormatSchemaWithConstraints(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := Scaffold(); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, schemaPath, `table User {
Int id: @id @default(autoinc())
String email: @maxLen(30) @unique @minLen(5) @pattern("^[^@]+@[^@]+$")
Int age: @max(150) @nonNegative @min(0)
Int? limit
@@check(limit == null || limit >= age)
}`)
	changed, err := FormatSchema(false)
	if err != nil || !changed {
		t.Fatalf("format schema: changed=%v err=%v", changed, err)
	}
	gotBytes, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(gotBytes)
	want := `table User {
  Int id: @id @default(autoinc())
  String email: @unique @minLen(5) @maxLen(30) @pattern("^[^@]+@[^@]+$")
  Int age: @nonNegative @min(0) @max(150)
  Int? limit

  @@check(limit == null || limit >= age)
}
`
	if got != want {
		t.Fatalf("formatted mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
	// Formatting again should be a no-op.
	if changed, err := FormatSchema(true); err != nil || changed {
		t.Fatalf("expected idempotent format, got changed=%v err=%v", changed, err)
	}
}

func TestPlanTableCheckChanges(t *testing.T) {
	doc, err := parseSchema(strings.NewReader(`
		table User {
			Int id: @id @default(autoinc())
			String email: @unique @minLen(5) @maxLen(50) @pattern("^[^@]+@[^@]+$")
			Decimal balance: @min(-5.5)
			DateTime startAt
			DateTime endAt

			@@check(endAt > startAt)
		}
	`))
	if err != nil {
		t.Fatal(err)
	}
	tbl := doc.tables[0]

	// Case 1: Existing DB already matches with PostgreSQL-reformatted pg_get_constraintdef output.
	tableChkName := tableCheckConstraintName(tbl.name, tbl.checks[0])
	existingMatching := []databaseCheck{
		{name: checkConstraintName("User", "email", checkMinLen), definition: `CHECK ((char_length(email) >= 5))`},
		{name: checkConstraintName("User", "email", checkMaxLen), definition: `CHECK ((char_length("email") <= 50))`},
		{name: checkConstraintName("User", "email", checkPattern), definition: `CHECK ((email ~ '^[^@]+@[^@]+$'::text))`},
		{name: checkConstraintName("User", "balance", checkMin), definition: `CHECK ((balance >= ('-5.5'::numeric)))`},
		{name: tableChkName, definition: `CHECK (("endAt" > "startAt"))`},
		{name: "custom_manual_check", definition: `CHECK (jsonb_typeof(meta) = 'object')`},
	}
	drops, adds := planTableCheckChanges(tbl, existingMatching)
	if len(drops) != 0 || len(adds) != 0 {
		t.Fatalf("expected no changes when PG checks match, got drops=%v adds=%v", drops, adds)
	}

	// Case 2: maxLen changed (30 -> 50), pattern missing, old chk_User_age_positive removed, custom check preserved.
	existingDrifted := []databaseCheck{
		{name: checkConstraintName("User", "email", checkMinLen), definition: `CHECK ((char_length(email) >= 5))`},
		{name: checkConstraintName("User", "email", checkMaxLen), definition: `CHECK ((char_length(email) <= 30))`},
		{name: checkConstraintName("User", "balance", checkMin), definition: `CHECK ((balance >= '-5.5'::numeric))`},
		{name: tableChkName, definition: `CHECK (("endAt" > "startAt"))`},
		{name: "chk_User_age_positive", definition: `CHECK ((age > 0))`},
		{name: "custom_manual_check", definition: `CHECK (true)`},
	}
	drops, adds = planTableCheckChanges(tbl, existingDrifted)
	dropJoined := strings.Join(drops, "\n")
	addJoined := strings.Join(adds, "\n")
	if !strings.Contains(dropJoined, `DROP CONSTRAINT "chk_User_email_maxLen"`) {
		t.Errorf("expected drop of changed maxLen constraint, got:\n%s", dropJoined)
	}
	if !strings.Contains(dropJoined, `DROP CONSTRAINT "chk_User_age_positive"`) {
		t.Errorf("expected drop of removed chk_ constraint, got:\n%s", dropJoined)
	}
	if strings.Contains(dropJoined, "custom_manual_check") {
		t.Errorf("should not drop non-Quartz custom check constraint:\n%s", dropJoined)
	}
	if !strings.Contains(addJoined, `ADD CONSTRAINT "chk_User_email_maxLen" CHECK (char_length("email") <= 50)`) {
		t.Errorf("expected re-add of updated maxLen constraint, got:\n%s", addJoined)
	}
	if !strings.Contains(addJoined, `ADD CONSTRAINT "chk_User_email_pattern" CHECK ("email" ~ '^[^@]+@[^@]+$')`) {
		t.Errorf("expected add of new pattern constraint, got:\n%s", addJoined)
	}
}

func TestIntrospectPGCheckMapping(t *testing.T) {
	enums := map[string]enumDef{"Role": {name: "Role", values: []string{"Admin", "Member"}}}
	cols := []column{
		{name: "email", typ: fieldTypes["String"]},
		{name: "payload", typ: fieldTypes["Bytes"]},
		{name: "age", typ: fieldTypes["Int"]},
		{name: "score", typ: fieldTypes["Int"]},
		{name: "debt", typ: fieldTypes["Int"]},
		{name: "balance", typ: fieldTypes["Decimal"]},
		{name: "startAt", typ: fieldTypes["DateTime"]},
		{name: "endAt", typ: fieldTypes["DateTime"]},
		{name: "note", typ: fieldTypes["String"], nullable: true},
		{name: "role", typ: fieldType{name: "Role", sql: `"Role"`, goType: "Role", isEnum: true}},
	}

	fieldTests := []struct {
		def     string
		wantCol string
		wantQ   string
	}{
		{`CHECK ((char_length(email) >= 5))`, "email", "@minLen(5)"},
		{`CHECK ((char_length("email") <= 30))`, "email", "@maxLen(30)"},
		{`CHECK ((email ~ '^[^@]+@[^@]+$'::text))`, "email", `@pattern("^[^@]+@[^@]+$")`},
		{`CHECK ((octet_length(payload) >= 1))`, "payload", "@minLen(1)"},
		{`CHECK ((octet_length(payload) <= 64))`, "payload", "@maxLen(64)"},
		{`CHECK ((score > 0))`, "score", "@positive"},
		{`CHECK ((debt < 0))`, "debt", "@negative"},
		{`CHECK ((age >= 0))`, "age", "@nonNegative"},
		{`CHECK ((age >= 18))`, "age", "@min(18)"},
		{`CHECK ((age <= 120))`, "age", "@max(120)"},
		{`CHECK ((balance >= ('-5.5'::numeric)))`, "balance", "@min(-5.5)"},
	}
	for _, tc := range fieldTests {
		col, fc, tchk, ok := introspectPGCheck(tc.def, cols, enums)
		if !ok || fc == nil || tchk != nil {
			t.Fatalf("def %q: expected fieldCheck, got col=%q fc=%v tc=%v ok=%v", tc.def, col, fc, tchk, ok)
		}
		if col != tc.wantCol || fc.quartz() != tc.wantQ {
			t.Errorf("def %q: got (%s, %s), want (%s, %s)", tc.def, col, fc.quartz(), tc.wantCol, tc.wantQ)
		}
	}

	tableTests := []struct {
		def   string
		wantQ string
	}{
		{`CHECK (("endAt" > "startAt"))`, `endAt > startAt`},
		{`CHECK (((role = 'Admin'::"Role") OR (note IS NOT NULL)))`, `role == Admin || note != null`},
	}
	for _, tc := range tableTests {
		_, fc, tchk, ok := introspectPGCheck(tc.def, cols, enums)
		if !ok || fc != nil || tchk == nil {
			t.Fatalf("def %q: expected tableCheck, got fc=%v tc=%v ok=%v", tc.def, fc, tchk, ok)
		}
		if got := tchk.expr.quartzExpr(); got != tc.wantQ {
			t.Errorf("def %q: got %q, want %q", tc.def, got, tc.wantQ)
		}
	}

	if _, _, _, ok := introspectPGCheck(`CHECK ((lower(email) = email))`, cols, enums); ok {
		t.Error("expected unsupported SQL function check to return ok=false")
	}
}

func TestGeneratedClientValidationAndErrorsOffline(t *testing.T) {
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if err := Scaffold(); err != nil {
		t.Fatal(err)
	}

	// Verify reserved error identifier collision check.
	writeTestFile(t, schemaPath, "table Error { Int id: @id }")
	if _, err := Generate(); err == nil || !strings.Contains(err.Error(), "Quartz uses for errors") {
		t.Fatalf("expected collision with Quartz Error type, got %v", err)
	}

	writeTestFile(t, schemaPath, `
		enum Role {
			Admin
			Member
		}

		table User {
			Int id: @id @default(autoinc())
			String email: @unique @minLen(5) @maxLen(30) @pattern("^[^@]+@[^@]+$")
			String? bio: @maxLen(10)
			Bytes? token: @minLen(2) @maxLen(4)
			Int age: @min(18) @max(120)
			Int score: @positive
			Int? penalty: @negative
			Decimal balance: @nonNegative @default("0.00")
			Float rating: @min(0.0) @max(5.0)
			Role role: @default(Member)
			DateTime startAt
			DateTime endAt

			@@check(endAt > startAt)
			@@check(bio == null || role == Admin)
		}
	`)
	if _, err := Generate(); err != nil {
		t.Fatal(err)
	}

	goModData, err := os.ReadFile(filepath.Join(repo, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, "go.mod", strings.Replace(string(goModData), "module github.com/ArdaKoksall/quartz", "module example.test/offline", 1))
	if data, err := os.ReadFile(filepath.Join(repo, "go.sum")); err == nil {
		writeTestFile(t, "go.sum", string(data))
	}

	testSrc := `package quartzgen

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type fakeRow struct{ err error }

func (r fakeRow) Scan(...any) error { return r.err }

type fakeDB struct {
	rowErr  error
	execErr error
	called  int
}

func (f *fakeDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	f.called++
	return pgconn.CommandTag{}, f.execErr
}
func (f *fakeDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	f.called++
	return nil, f.execErr
}
func (f *fakeDB) QueryRow(context.Context, string, ...any) pgx.Row {
	f.called++
	return fakeRow{err: f.rowErr}
}

func ptr[T any](v T) *T { return &v }

func validCreate() UserCreate {
	t0 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	return UserCreate{
		Email:   "alice@example.test",
		Age:     25,
		Score:   10,
		Rating:  4.5,
		StartAt: t0,
		EndAt:   t0.Add(time.Hour),
	}
}

func TestValidationRules(t *testing.T) {
	if err := validCreate().Validate(); err != nil {
		t.Fatalf("valid input failed: %v", err)
	}

	// UTF-8 rune counting: "ğüşiö" is 5 runes (10 bytes), should satisfy @minLen(5) and fail @pattern.
	// "a@ğüş" is 5 runes and matches @pattern.
	u := validCreate()
	u.Email = "a@ğüş"
	if err := u.Validate(); err != nil {
		t.Fatalf("5-rune UTF-8 email should pass @minLen(5): %v", err)
	}

	badCases := []struct {
		name      string
		mutate    func(*UserCreate)
		wantCode  ErrorCode
		wantRule  string
		wantField string
	}{
		{"minLen", func(c *UserCreate) { c.Email = "a@b" }, CodeValidation, "minLen", "email"},
		{"maxLen", func(c *UserCreate) { c.Email = "a@" + "123456789012345678901234567890" }, CodeValidation, "maxLen", "email"},
		{"pattern", func(c *UserCreate) { c.Email = "not-an-email" }, CodeValidation, "pattern", "email"},
		{"nullable maxLen", func(c *UserCreate) { c.Bio = ptr("12345678901"); c.Role = ptr(RoleAdmin) }, CodeValidation, "maxLen", "bio"},
		{"bytes minLen", func(c *UserCreate) { c.Token = ptr([]byte{1}) }, CodeValidation, "minLen", "token"},
		{"bytes maxLen", func(c *UserCreate) { c.Token = ptr([]byte{1, 2, 3, 4, 5}) }, CodeValidation, "maxLen", "token"},
		{"min", func(c *UserCreate) { c.Age = 17 }, CodeValidation, "min", "age"},
		{"max", func(c *UserCreate) { c.Age = 121 }, CodeValidation, "max", "age"},
		{"positive zero", func(c *UserCreate) { c.Score = 0 }, CodeValidation, "positive", "score"},
		{"negative zero", func(c *UserCreate) { c.Penalty = ptr(int32(0)) }, CodeValidation, "negative", "penalty"},
		{"decimal negative", func(c *UserCreate) { c.Balance = ptr("-0.01") }, CodeValidation, "nonNegative", "balance"},
		{"decimal invalid", func(c *UserCreate) { c.Balance = ptr("1/2") }, CodeInvalidInput, "", "balance"},
		{"float NaN", func(c *UserCreate) { c.Rating = math.NaN() }, CodeValidation, "min", "rating"},
		{"enum invalid", func(c *UserCreate) { c.Role = ptr(Role("Hacker")) }, CodeValidation, "enum", "role"},
		{"table check date", func(c *UserCreate) { c.EndAt = c.StartAt }, CodeValidation, "check", ""},
		{"table check or", func(c *UserCreate) { c.Bio = ptr("hello"); c.Role = ptr(RoleMember) }, CodeValidation, "check", ""},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			in := validCreate()
			tc.mutate(&in)
			err := in.Validate()
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			qerr, ok := AsError(err)
			if !ok {
				t.Fatalf("expected *Error, got %T: %v", err, err)
			}
			if qerr.Code != tc.wantCode {
				t.Errorf("code = %s, want %s (msg: %s)", qerr.Code, tc.wantCode, qerr.Message)
			}
			if tc.wantRule != "" && qerr.Rule != tc.wantRule {
				t.Errorf("rule = %q, want %q", qerr.Rule, tc.wantRule)
			}
			if tc.wantField != "" && qerr.Field != tc.wantField {
				t.Errorf("field = %q, want %q", qerr.Field, tc.wantField)
			}
		})
	}

	// Table check referencing defaulted Role is skipped when Role is omitted on Create,
	// and enforced when Role is supplied.
	u = validCreate()
	u.Bio = ptr("hello")
	if err := u.Validate(); err != nil {
		t.Fatalf("expected @@check with omitted defaulted Role to defer to Postgres, got %v", err)
	}
	u.Role = ptr(RoleAdmin)
	if err := u.Validate(); err != nil {
		t.Fatalf("expected @@check with RoleAdmin to pass, got %v", err)
	}

	// Update validation catches bad fields and table checks when all referenced fields are set.
	if err := (UserUpdate{Score: ptr(int32(-1))}).Validate(); !IsCode(err, CodeValidation) {
		t.Fatalf("expected CodeValidation on Update, got %v", err)
	}
	t0 := time.Now().UTC()
	if err := (UserUpdate{StartAt: &t0, EndAt: &t0}).Validate(); !IsCode(err, CodeValidation) {
		t.Fatalf("expected CodeValidation on Update @@check, got %v", err)
	}
	// Partial update (only StartAt) skips cross-column @@check in Go (DB enforces it).
	if err := (UserUpdate{StartAt: &t0}).Validate(); err != nil {
		t.Fatalf("unexpected error on partial update: %v", err)
	}
}

func TestWriteStopsBeforeDBAndWrapsPGErrors(t *testing.T) {
	ctx := t.Context()
	db := &fakeDB{}
	client := New(db)

	bad := validCreate()
	bad.Score = 0
	if _, err := client.User.CreateOne(ctx, bad); !IsCode(err, CodeValidation) {
		t.Fatalf("expected CodeValidation, got %v", err)
	}
	if db.called != 0 {
		t.Fatalf("DB should not be called on client-side validation failure, called=%d", db.called)
	}

	// pgx.ErrNoRows -> CodeNotFound while preserving errors.Is(err, pgx.ErrNoRows).
	db.rowErr = pgx.ErrNoRows
	_, err := client.User.FindOne(ctx, UserByID(42))
	if !IsCode(err, CodeNotFound) || !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected CodeNotFound wrapping pgx.ErrNoRows, got %v", err)
	}

	// PostgreSQL SQLSTATE error code mapping.
	pgCases := []struct {
		sqlState string
		want     ErrorCode
	}{
		{"23505", CodeUniqueViolation},
		{"23503", CodeForeignKey},
		{"23514", CodeCheckViolation},
		{"23502", CodeNotNull},
		{"22P02", CodeInvalidInput},
		{"22021", CodeInvalidInput},
		{"42P01", CodeDatabase},
	}
	for _, tc := range pgCases {
		db.rowErr = &pgconn.PgError{
			Code:           tc.sqlState,
			TableName:      "User",
			ColumnName:     "email",
			ConstraintName: "chk_User_email_minLen",
			Message:        "simulated error",
		}
		_, err := client.User.CreateOne(ctx, validCreate())
		qerr, ok := AsError(err)
		if !ok || qerr.Code != tc.want {
			t.Fatalf("SQLSTATE %s: got %v, want %s", tc.sqlState, err, tc.want)
		}
		var raw *pgconn.PgError
		if !errors.As(err, &raw) || raw.Code != tc.sqlState {
			t.Fatalf("SQLSTATE %s: Unwrap did not preserve *pgconn.PgError", tc.sqlState)
		}
	}

	// Client argument guard returns CodeInvalidInput.
	if _, err := client.User.FindOne(ctx, UserWhereUnique{}); !IsCode(err, CodeInvalidInput) {
		t.Fatalf("expected CodeInvalidInput for empty selector, got %v", err)
	}
}
`
	writeTestFile(t, filepath.Join("quartzgen", "validation_test.go"), testSrc)
	goBin, err := exec.LookPath("go")
	if err != nil {
		// Fallback to the running test binary's toolchain if go isn't on PATH.
		if envGo := os.Getenv("QUARTZ_TEST_GO"); envGo != "" {
			goBin = envGo
		} else {
			goBin = "go"
		}
	}
	cmd := exec.Command(goBin, "test", "-v", "./quartzgen")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated offline client tests failed: %v\n%s", err, output)
	}
}
