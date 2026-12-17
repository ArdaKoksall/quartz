package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIBasicCommands(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx := context.Background()

	var out, errOut bytes.Buffer
	if code := run(ctx, []string{"--help"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "db reset") || !strings.Contains(out.String(), "doctor") {
		t.Fatalf("--help: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"--version"}, &out, &errOut); code != 0 || !strings.HasPrefix(out.String(), "quartz ") {
		t.Fatalf("--version: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"unknown"}, &out, &errOut); code != 2 {
		t.Fatalf("unknown command: code=%d, want 2", code)
	}

	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"scaffold"}, &out, &errOut); code != 0 {
		t.Fatalf("scaffold: code=%d err=%q", code, errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"validate"}, &out, &errOut); code != 0 {
		t.Fatalf("validate: code=%d err=%q", code, errOut.String())
	}

	// Unformatted schema should fail fmt --check and pass after fmt.
	if err := os.WriteFile("quartz/schema.quartz", []byte("table User{Int id:@id @default(autoinc()) String email:@unique}"), 0644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"fmt", "--check"}, &out, &errOut); code != 1 {
		t.Fatalf("fmt --check unformatted: code=%d, want 1", code)
	}
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"fmt"}, &out, &errOut); code != 0 {
		t.Fatalf("fmt: code=%d err=%q", code, errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"fmt", "--check"}, &out, &errOut); code != 0 {
		t.Fatalf("fmt --check after fmt: code=%d err=%q", code, errOut.String())
	}

	// migrate new requires 0_init first and error includes subcommand name.
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"migrate", "new", "custom"}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "quartz migrate new:") {
		t.Fatalf("migrate new without 0_init: code=%d err=%q", code, errOut.String())
	}

	// Create 0_init and test migrate new + migrate new --with-down + migrate verify --offline.
	if err := os.MkdirAll(filepath.Join("quartz", "migrations", "0_init"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("quartz", "migrations", "0_init", "migration.sql"), []byte("SELECT 1;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"migrate", "new", "--with-down", "add_note"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "1_add_note") {
		t.Fatalf("migrate new --with-down: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
	if _, err := os.Stat(filepath.Join("quartz", "migrations", "1_add_note", "down.sql")); err != nil {
		t.Fatalf("expected down.sql to be created: %v", err)
	}

	// Comment-only migration must fail migrate verify --offline (Bug B13).
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"migrate", "verify", "--offline"}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "only comments") {
		t.Fatalf("expected comment-only migration verify failure, got code=%d err=%q", code, errOut.String())
	}

	// Fill in SQL and verify offline succeeds.
	if err := os.WriteFile(filepath.Join("quartz", "migrations", "1_add_note", "migration.sql"), []byte("SELECT 1;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"migrate", "verify", "--offline"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "Verified 2 local migration(s) offline") {
		t.Fatalf("migrate verify --offline: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
}

func TestCLIGlobalDirAndDestructiveGuards(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "subapp")
	if err := os.MkdirAll(ws, 0755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	ctx := context.Background()

	var out, errOut bytes.Buffer
	if code := run(ctx, []string{"-C", ws, "scaffold"}, &out, &errOut); code != 0 {
		t.Fatalf("-C scaffold: code=%d err=%q", code, errOut.String())
	}
	if _, err := os.Stat(filepath.Join(ws, "config.quartz")); err != nil {
		t.Fatalf("expected config.quartz in subapp: %v", err)
	}
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"--dir=" + ws, "validate"}, &out, &errOut); code != 0 {
		t.Fatalf("--dir= validate: code=%d err=%q", code, errOut.String())
	}

	// Non-interactive destructive commands without --force must refuse before touching Postgres.
	t.Setenv("DATABASE_URL", "postgres://postgres:postgres@127.0.0.1:5432/mydb?sslmode=disable")
	for _, cmd := range [][]string{
		{"-C", ws, "db", "drop"},
		{"-C", ws, "db", "reset"},
		{"-C", ws, "db", "reset", "--hard"},
		{"-C", ws, "migrate", "reset"},
		{"-C", ws, "db", "truncate"},
		{"-C", ws, "migrate", "down"},
	} {
		out.Reset()
		errOut.Reset()
		code := runWithInput(ctx, cmd, strings.NewReader(""), &out, &errOut, false)
		if code != 1 || !strings.Contains(errOut.String(), "--force") {
			t.Fatalf("%v non-interactive: code=%d err=%q, want --force refusal", cmd, code, errOut.String())
		}
	}

	// Interactive db drop with wrong database name aborts cleanly.
	out.Reset()
	errOut.Reset()
	code := runWithInput(ctx, []string{"-C", ws, "db", "drop"}, strings.NewReader("wrong_db\n"), &out, &errOut, true)
	if code != 1 || !strings.Contains(errOut.String(), "Aborted.") {
		t.Fatalf("interactive db drop wrong name: code=%d err=%q", code, errOut.String())
	}

	// Interactive db reset with "n" aborts cleanly.
	out.Reset()
	errOut.Reset()
	code = runWithInput(ctx, []string{"-C", ws, "db", "reset"}, strings.NewReader("n\n"), &out, &errOut, true)
	if code != 1 || !strings.Contains(errOut.String(), "Aborted.") {
		t.Fatalf("interactive db reset decline: code=%d err=%q", code, errOut.String())
	}
}

func TestArgParsers(t *testing.T) {
	if opts, ok := parsePlanArgs([]string{"--dry-run"}); !ok || !opts.DryRun || opts.Name != "" || opts.AllowDestructive {
		t.Fatalf("parsePlanArgs(--dry-run) = %+v, %v", opts, ok)
	}
	if opts, ok := parsePlanArgs([]string{"--dry-run", "--allow-destructive"}); !ok || !opts.DryRun || !opts.AllowDestructive {
		t.Fatalf("parsePlanArgs(--dry-run --allow-destructive) = %+v, %v", opts, ok)
	}
	if _, ok := parsePlanArgs([]string{"--dry-run", "ignored_name"}); ok {
		t.Fatal("parsePlanArgs(--dry-run with name) should fail")
	}
	if opts, ok := parsePlanArgs([]string{"add_posts"}); !ok || opts.DryRun || opts.Name != "add_posts" {
		t.Fatalf("parsePlanArgs(add_posts) = %+v, %v", opts, ok)
	}
	if _, ok := parsePlanArgs(nil); ok {
		t.Fatal("parsePlanArgs(nil) should fail")
	}

	if opts, ok := parseResetArgs([]string{"--hard", "--schema-only", "--force", "--skip-seed", "--skip-generate"}); !ok || !opts.Hard || !opts.SchemaOnly || !opts.Force || !opts.SkipSeed || !opts.SkipGenerate {
		t.Fatalf("parseResetArgs full = %+v, %v", opts, ok)
	}
	if _, ok := parseResetArgs([]string{"--force", "-f"}); ok {
		t.Fatal("duplicate --force/-f should fail")
	}

	if steps, force, ok := parseDownArgs([]string{"--steps", "3", "-f"}); !ok || steps != 3 || !force {
		t.Fatalf("parseDownArgs = %d, %v, %v", steps, force, ok)
	}
	if _, _, ok := parseDownArgs([]string{"--steps=0"}); ok {
		t.Fatal("parseDownArgs(--steps=0) should fail")
	}

	if format, exitCode, ok := parseDiffArgs([]string{"--format=sql", "--exit-code"}); !ok || format != "sql" || !exitCode {
		t.Fatalf("parseDiffArgs = %q, %v, %v", format, exitCode, ok)
	}
	if _, _, ok := parseDiffArgs([]string{"--format=xml"}); ok {
		t.Fatal("parseDiffArgs(--format=xml) should fail")
	}

	if name, unapply, ok := parseResolveArgs([]string{"--applied", "0_init"}); !ok || name != "0_init" || unapply {
		t.Fatalf("parseResolveArgs(--applied) = %q, %v, %v", name, unapply, ok)
	}
	if name, unapply, ok := parseResolveArgs([]string{"--unapply=1_posts"}); !ok || name != "1_posts" || !unapply {
		t.Fatalf("parseResolveArgs(--unapply) = %q, %v, %v", name, unapply, ok)
	}

	if execOpts, ok := parseExecArgs([]string{"--sql", "SELECT 1;", "--no-tx"}); !ok || execOpts.sql != "SELECT 1;" || !execOpts.noTx {
		t.Fatalf("parseExecArgs = %+v, %v", execOpts, ok)
	}
	if _, ok := parseExecArgs([]string{"--sql", "SELECT 1;", "--stdin"}); ok {
		t.Fatal("parseExecArgs with two sources should fail")
	}

	if addr, ok := parsePanelArgs([]string{"--port", "8080"}); !ok || addr != "127.0.0.1:8080" {
		t.Fatalf("parsePanelArgs(--port 8080) = %q, %v", addr, ok)
	}
	if addr, ok := parsePanelArgs([]string{"--port=5557"}); !ok || addr != "127.0.0.1:5557" {
		t.Fatalf("parsePanelArgs(--port=5557) = %q, %v", addr, ok)
	}
	if addr, ok := parsePanelArgs([]string{"--addr", "localhost:9999"}); !ok || addr != "localhost:9999" {
		t.Fatalf("parsePanelArgs(--addr) = %q, %v", addr, ok)
	}
	if _, ok := parsePanelArgs([]string{"--port", "99999"}); ok {
		t.Fatal("parsePanelArgs out-of-range port should fail")
	}
}
