package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"

	"github.com/ArdaKoksall/quartz/internal/quartz"
)

var version string

const usage = `Usage: quartz <command>

  scaffold                        Create starter workspace files
  validate                        Check workspace files offline
  fmt [--check]                   Format quartz/schema.quartz canonically
  introspect [--write]            Generate a Quartz schema from PostgreSQL
  init                            Create the database if needed and apply migrations
  migrate plan [--dry-run] [name] Draft SQL for additive schema changes
  migrate new <name>              Create an empty numbered SQL migration
  migrate status                  Show applied and pending migrations
  migrate apply                   Apply pending migrations to an existing database
  migrate baseline                Record an already-applied legacy 0_init migration
  generate                        Generate the typed Go client
  panel [--port N | --addr H:P]   Browse the local database
  --version                       Print the Quartz version
  --help                          Show this help
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, out, errOut io.Writer) int {
	invalidUsage := func() int {
		fmt.Fprint(errOut, usage)
		return 2
	}
	if len(args) == 0 {
		return invalidUsage()
	}
	command := args[0]
	rest := args[1:]
	var err error
	switch command {
	case "help", "--help", "-h":
		if len(rest) != 0 {
			return invalidUsage()
		}
		fmt.Fprint(out, usage)
	case "version", "--version":
		if len(rest) != 0 {
			return invalidUsage()
		}
		fmt.Fprintln(out, "quartz", releaseVersion())
	case "scaffold":
		if len(rest) != 0 {
			return invalidUsage()
		}
		if err = quartz.Scaffold(); err == nil {
			fmt.Fprintln(out, "Quartz workspace files are ready.")
		}
	case "validate":
		if len(rest) != 0 {
			return invalidUsage()
		}
		if err = quartz.Validate(); err == nil {
			fmt.Fprintln(out, "Quartz workspace is valid.")
		}
	case "fmt":
		checkOnly := false
		if len(rest) == 1 && rest[0] == "--check" {
			checkOnly = true
		} else if len(rest) != 0 {
			return invalidUsage()
		}
		var changed bool
		changed, err = quartz.FormatSchema(checkOnly)
		if err == nil {
			if checkOnly && changed {
				fmt.Fprintln(errOut, "quartz fmt: quartz/schema.quartz is not formatted.")
				return 1
			}
			if changed {
				fmt.Fprintln(out, "Formatted quartz/schema.quartz.")
			} else {
				fmt.Fprintln(out, "quartz/schema.quartz is already formatted.")
			}
		}
	case "introspect":
		write := false
		if len(rest) == 1 && rest[0] == "--write" {
			write = true
		} else if len(rest) != 0 {
			return invalidUsage()
		}
		var result quartz.IntrospectResult
		result, err = quartz.Introspect(ctx)
		if err == nil {
			for _, warning := range result.Warnings {
				fmt.Fprintf(errOut, "warning: %s\n", warning)
			}
			if write {
				if err = quartz.WriteIntrospectedSchema(result.Schema); err == nil {
					fmt.Fprintln(out, "Wrote introspected schema to quartz/schema.quartz.")
				}
			} else {
				fmt.Fprint(out, result.Schema)
			}
		}
	case "init":
		if len(rest) != 0 {
			return invalidUsage()
		}
		var database string
		database, err = quartz.Init(ctx)
		if err == nil {
			fmt.Fprintf(out, "Initialized database %q.\n", database)
		}
	case "panel":
		addr, ok := parsePanelArgs(rest)
		if !ok {
			return invalidUsage()
		}
		err = quartz.PanelWithAddr(ctx, out, addr)
	case "generate":
		if len(rest) != 0 {
			return invalidUsage()
		}
		var path string
		path, err = quartz.Generate()
		if err == nil {
			fmt.Fprintf(out, "Generated Quartz client at %s.\n", path)
		}
	case "migrate":
		if len(rest) == 0 {
			return invalidUsage()
		}
		switch rest[0] {
		case "plan":
			dryRun, name, ok := parsePlanArgs(rest[1:])
			if !ok {
				return invalidUsage()
			}
			if dryRun {
				var sql string
				sql, err = quartz.PlanMigrationDryRun(ctx)
				if err == nil && sql == "" {
					fmt.Fprintln(out, "No schema additions to migrate.")
				} else if err == nil {
					fmt.Fprint(out, sql)
				}
			} else {
				var path string
				path, err = quartz.PlanMigration(ctx, name)
				if err == nil && path == "" {
					fmt.Fprintln(out, "No schema additions to migrate.")
				} else if err == nil {
					fmt.Fprintf(out, "Drafted migration at %s.\n", path)
				}
			}
		case "new":
			if len(rest) != 2 {
				return invalidUsage()
			}
			var path string
			path, err = quartz.NewMigration(ctx, rest[1])
			if err == nil {
				fmt.Fprintf(out, "Created migration at %s.\n", path)
			}
		case "status":
			if len(rest) != 1 {
				return invalidUsage()
			}
			var status []quartz.MigrationStatus
			status, err = quartz.Status(ctx)
			for _, migration := range status {
				state := "pending"
				if migration.Applied {
					state = "applied"
				}
				fmt.Fprintf(out, "%-7s %s\n", state, migration.Name)
			}
		case "apply":
			if len(rest) != 1 {
				return invalidUsage()
			}
			if err = quartz.Migrate(ctx, false); err == nil {
				fmt.Fprintln(out, "Quartz migrations are up to date.")
			}
		case "baseline":
			if len(rest) != 1 {
				return invalidUsage()
			}
			if err = quartz.Migrate(ctx, true); err == nil {
				fmt.Fprintln(out, "Initial migration is recorded.")
			}
		default:
			return invalidUsage()
		}
	default:
		return invalidUsage()
	}

	if err != nil {
		fmt.Fprintf(errOut, "quartz %s: %v\n", command, err)
		return 1
	}
	return 0
}

func parsePlanArgs(args []string) (dryRun bool, name string, ok bool) {
	for _, arg := range args {
		if arg == "--dry-run" {
			if dryRun {
				return false, "", false
			}
			dryRun = true
			continue
		}
		if strings.HasPrefix(arg, "-") || name != "" {
			return false, "", false
		}
		name = arg
	}
	if !dryRun && name == "" {
		return false, "", false
	}
	return dryRun, name, true
}

func parsePanelArgs(args []string) (string, bool) {
	if len(args) == 0 {
		return "", true
	}
	if len(args) == 1 {
		if port, ok := strings.CutPrefix(args[0], "--port="); ok {
			return portToAddr(port)
		}
		if addr, ok := strings.CutPrefix(args[0], "--addr="); ok && addr != "" {
			return addr, true
		}
		return "", false
	}
	if len(args) == 2 {
		switch args[0] {
		case "--port":
			return portToAddr(args[1])
		case "--addr":
			return args[1], args[1] != ""
		}
	}
	return "", false
}

func portToAddr(port string) (string, bool) {
	n, err := strconv.Atoi(port)
	if err != nil || n < 0 || n > 65535 {
		return "", false
	}
	return fmt.Sprintf("127.0.0.1:%d", n), true
}

func releaseVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}
