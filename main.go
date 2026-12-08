package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/ArdaKoksall/quartz/internal/quartz"
)

var version string

const usage = `Usage: quartz <command>

  scaffold                Create starter workspace files
  validate                Check workspace files offline
  init                    Create the database if needed and apply migrations
  migrate plan <name>     Draft SQL for new tables and nullable columns
  migrate status          Show applied and pending migrations
  migrate apply           Apply pending migrations to an existing database
  migrate baseline        Record an already-applied legacy 0_init migration
  generate                Generate the typed Go client
  panel                   Browse the local database
  --version               Print the Quartz version
  --help                  Show this help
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
	if len(args) == 0 || (args[0] != "migrate" && len(args) != 1) {
		return invalidUsage()
	}
	command := args[0]
	var err error
	switch command {
	case "help", "--help", "-h":
		fmt.Fprint(out, usage)
	case "version", "--version":
		fmt.Fprintln(out, "quartz", releaseVersion())
	case "scaffold":
		if err = quartz.Scaffold(); err == nil {
			fmt.Fprintln(out, "Quartz workspace files are ready.")
		}
	case "validate":
		if err = quartz.Validate(); err == nil {
			fmt.Fprintln(out, "Quartz workspace is valid.")
		}
	case "init":
		var database string
		database, err = quartz.Init(ctx)
		if err == nil {
			fmt.Fprintf(out, "Initialized database %q.\n", database)
		}
	case "panel":
		err = quartz.Panel(ctx, out)
	case "generate":
		var path string
		path, err = quartz.Generate()
		if err == nil {
			fmt.Fprintf(out, "Generated Quartz client at %s.\n", path)
		}
	case "migrate":
		if len(args) == 3 && args[1] == "plan" {
			var path string
			path, err = quartz.PlanMigration(ctx, args[2])
			if err == nil && path == "" {
				fmt.Fprintln(out, "No schema additions to migrate.")
			} else if err == nil {
				fmt.Fprintf(out, "Drafted migration at %s.\n", path)
			}
			break
		}
		if len(args) != 2 {
			return invalidUsage()
		}
		switch args[1] {
		case "status":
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
			if err = quartz.Migrate(ctx, false); err == nil {
				fmt.Fprintln(out, "Quartz migrations are up to date.")
			}
		case "baseline":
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

func releaseVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}
