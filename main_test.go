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
	if code := run(ctx, []string{"--help"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "introspect") {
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

	// migrate new requires 0_init first.
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"migrate", "new", "custom"}, &out, &errOut); code != 1 {
		t.Fatalf("migrate new without 0_init: code=%d, want 1", code)
	}

	// Create 0_init and test migrate new.
	if err := os.MkdirAll(filepath.Join("quartz", "migrations", "0_init"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("quartz", "migrations", "0_init", "migration.sql"), []byte("SELECT 1;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"migrate", "new", "add_note"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "1_add_note") {
		t.Fatalf("migrate new: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
}

func TestArgParsers(t *testing.T) {
	if dryRun, name, ok := parsePlanArgs([]string{"--dry-run"}); !ok || !dryRun || name != "" {
		t.Fatalf("parsePlanArgs(--dry-run) = %v, %q, %v", dryRun, name, ok)
	}
	if dryRun, name, ok := parsePlanArgs([]string{"add_posts"}); !ok || dryRun || name != "add_posts" {
		t.Fatalf("parsePlanArgs(add_posts) = %v, %q, %v", dryRun, name, ok)
	}
	if _, _, ok := parsePlanArgs(nil); ok {
		t.Fatal("parsePlanArgs(nil) should fail")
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
