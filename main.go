package main

import (
	"bufio"
	"context"
	"errors"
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

const usage = `Usage: quartz [-C <dir>] <command>

Workspace:
  scaffold                                Create starter workspace files
  validate                                Check workspace files offline
  fmt [--check]                           Format schema canonically
  introspect [--write]                    Generate a Quartz schema from PostgreSQL
  init                                    Create the database if needed and apply migrations
  generate                                Generate the typed Go client
  doctor                                  Run workspace and PostgreSQL health checks
  panel [--port N | --addr H:P]           Browse the local database

Database:
  db create                               Create the configured database if absent
  db drop [--force]                       Drop the configured database
  db reset [--hard] [--schema-only]       Reset database and re-apply migrations
           [--force] [--skip-seed]
           [--skip-generate]
  db truncate [--force] [table...]        Truncate tables (RESTART IDENTITY CASCADE)
  db seed [--file <path>]                 Run SQL seed file (default: quartz/seed.sql)
  db exec (--file <path> | --sql <sql>    Execute SQL against the configured database
          | --stdin) [--no-tx]
  db push [--dry-run] [--accept-data-loss] Push schema changes directly without migrations

Migrations:
  migrate plan [--dry-run]                Draft SQL for schema changes
               [--allow-destructive] [name]
  migrate new [--with-down] <name>        Create an empty numbered SQL migration
  migrate dev [name] [--allow-destructive] Plan, apply, and regenerate client in one step
              [--skip-generate]
  migrate status                          Show applied and pending migrations
  migrate apply                           Apply pending migrations to an existing database
  migrate down [--steps N] [--force]      Roll back applied migrations using down.sql
  migrate reset [same flags as db reset]  Alias for quartz db reset
  migrate diff [--format text|sql]        Show schema vs. database drift (read-only)
               [--exit-code]
  migrate resolve (--applied <name>       Record or remove a migration in quartz_meta.migrations
                  | --unapply <name>)
  migrate verify [--offline]              Verify local migrations and database checksums
  migrate baseline                        Record an already-applied legacy 0_init migration

Global:
  -C <dir>, --dir <dir>                   Run inside the specified workspace directory
  --version                               Print the Quartz version
  --help                                  Show this help
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := runWithInput(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, isTerminal(os.Stdin))
	stop()
	os.Exit(code)
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

func run(ctx context.Context, args []string, out, errOut io.Writer) int {
	return runWithInput(ctx, args, strings.NewReader(""), out, errOut, false)
}

func runWithInput(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer, interactive bool) int {
	invalidUsage := func() int {
		fmt.Fprint(errOut, usage)
		return 2
	}

	dir, args, ok := parseGlobalDirFlag(args)
	if !ok {
		return invalidUsage()
	}
	if dir != "" {
		origDir, err := os.Getwd()
		if err != nil {
			fmt.Fprintf(errOut, "quartz: %v\n", err)
			return 1
		}
		if err := os.Chdir(dir); err != nil {
			fmt.Fprintf(errOut, "quartz: %v\n", err)
			return 1
		}
		defer func() { _ = os.Chdir(origDir) }()
	}

	if len(args) == 0 {
		return invalidUsage()
	}
	command := args[0]
	rest := args[1:]
	errPrefix := "quartz " + command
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
				fmt.Fprintln(errOut, "quartz fmt: schema is not formatted.")
				return 1
			}
			if changed {
				fmt.Fprintln(out, "Formatted Quartz schema.")
			} else {
				fmt.Fprintln(out, "Quartz schema is already formatted.")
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
					fmt.Fprintln(out, "Wrote introspected schema.")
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
	case "doctor":
		if len(rest) != 0 {
			return invalidUsage()
		}
		report := quartz.Doctor(ctx)
		for _, c := range report.Checks {
			tag := "[OK]  "
			if c.Status == "warn" {
				tag = "[WARN]"
			} else if c.Status == "fail" {
				tag = "[FAIL]"
			}
			fmt.Fprintf(out, "%s %-13s %s\n", tag, c.Name, c.Detail)
		}
		if report.HasFailures() {
			return 1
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
	case "db":
		if len(rest) == 0 {
			return invalidUsage()
		}
		sub := rest[0]
		errPrefix = "quartz db " + sub
		switch sub {
		case "create":
			if len(rest) != 1 {
				return invalidUsage()
			}
			var database string
			var created bool
			database, created, err = quartz.CreateDatabase(ctx)
			if err == nil {
				if created {
					fmt.Fprintf(out, "Created database %q.\n", database)
				} else {
					fmt.Fprintf(out, "Database %q already exists.\n", database)
				}
			}
		case "drop":
			force, ok := parseForceOnlyArgs(rest[1:])
			if !ok {
				return invalidUsage()
			}
			hostPort, dbName, targetErr := quartz.TargetSummary()
			if targetErr != nil {
				err = targetErr
				break
			}
			if !force {
				confirmed, confirmErr := confirmDestructive(in, errOut, interactive,
					fmt.Sprintf("This will permanently DROP database %q on %s. All data will be lost.", dbName, hostPort),
					dbName)
				if confirmErr != nil {
					err = confirmErr
					break
				}
				if !confirmed {
					fmt.Fprintln(errOut, "Aborted.")
					return 1
				}
			}
			var dropped bool
			dbName, dropped, err = quartz.DropDatabase(ctx, force)
			if err == nil {
				if dropped {
					fmt.Fprintf(out, "Dropped database %q.\n", dbName)
				} else {
					fmt.Fprintf(out, "Database %q does not exist.\n", dbName)
				}
			}
		case "reset":
			opts, ok := parseResetArgs(rest[1:])
			if !ok {
				return invalidUsage()
			}
			code := runReset(ctx, opts, in, out, errOut, interactive, errPrefix)
			return code
		case "truncate":
			force, tables, ok := parseTruncateArgs(rest[1:])
			if !ok {
				return invalidUsage()
			}
			hostPort, dbName, targetErr := quartz.TargetSummary()
			if targetErr != nil {
				err = targetErr
				break
			}
			if !force {
				scope := "all tables"
				if len(tables) > 0 {
					scope = "table(s) " + strings.Join(tables, ", ")
				}
				confirmed, confirmErr := confirmYesNo(in, errOut, interactive,
					fmt.Sprintf("This will TRUNCATE %s in database %q on %s (RESTART IDENTITY CASCADE).", scope, dbName, hostPort))
				if confirmErr != nil {
					err = confirmErr
					break
				}
				if !confirmed {
					fmt.Fprintln(errOut, "Aborted.")
					return 1
				}
			}
			var truncated []string
			truncated, err = quartz.TruncateTables(ctx, tables)
			if err == nil {
				if len(truncated) == 0 {
					fmt.Fprintln(out, "No tables to truncate.")
				} else {
					fmt.Fprintf(out, "Truncated %d table(s): %s.\n", len(truncated), strings.Join(truncated, ", "))
				}
			}
		case "seed":
			filePath, ok := parseSeedArgs(rest[1:])
			if !ok {
				return invalidUsage()
			}
			var usedPath string
			usedPath, err = quartz.SeedDatabase(ctx, filePath)
			if err == nil {
				fmt.Fprintf(out, "Seeded database using %s.\n", usedPath)
			}
		case "exec":
			execOpts, ok := parseExecArgs(rest[1:])
			if !ok {
				return invalidUsage()
			}
			var sql string
			switch {
			case execOpts.useStdin:
				var raw []byte
				raw, err = io.ReadAll(in)
				sql = string(raw)
			case execOpts.filePath != "":
				var raw []byte
				raw, err = os.ReadFile(execOpts.filePath)
				sql = string(raw)
			default:
				sql = execOpts.sql
			}
			if err == nil {
				err = quartz.ExecSQL(ctx, sql, execOpts.noTx)
				if err == nil {
					fmt.Fprintln(out, "Executed SQL successfully.")
				}
			}
		case "push":
			pushOpts, ok := parsePushArgs(rest[1:])
			if !ok {
				return invalidUsage()
			}
			var sql string
			sql, err = quartz.PushSchema(ctx, pushOpts)
			if err == nil {
				if sql == "" {
					fmt.Fprintln(out, "Database is already in sync with schema.")
				} else if pushOpts.DryRun {
					fmt.Fprint(out, sql)
				} else {
					fmt.Fprintln(out, "Pushed schema changes to database.")
				}
			}
		default:
			return invalidUsage()
		}
	case "migrate":
		if len(rest) == 0 {
			return invalidUsage()
		}
		sub := rest[0]
		errPrefix = "quartz migrate " + sub
		switch sub {
		case "plan":
			opts, ok := parsePlanArgs(rest[1:])
			if !ok {
				return invalidUsage()
			}
			if opts.DryRun {
				var sql string
				sql, err = quartz.PlanMigrationWithOptions(ctx, opts)
				if err == nil && sql == "" {
					fmt.Fprintln(out, "No schema changes to migrate.")
				} else if err == nil {
					fmt.Fprint(out, sql)
				}
			} else {
				var path string
				path, err = quartz.PlanMigrationWithOptions(ctx, opts)
				if err == nil && path == "" {
					fmt.Fprintln(out, "No schema changes to migrate.")
				} else if err == nil {
					fmt.Fprintf(out, "Drafted migration at %s.\n", path)
				}
			}
		case "new":
			withDown, name, ok := parseNewMigrationArgs(rest[1:])
			if !ok {
				return invalidUsage()
			}
			var path string
			path, err = quartz.NewMigrationWithDown(ctx, name, withDown)
			if err == nil {
				if withDown {
					fmt.Fprintf(out, "Created migration at %s (with down.sql).\n", path)
				} else {
					fmt.Fprintf(out, "Created migration at %s.\n", path)
				}
			}
		case "dev":
			opts, ok := parseMigrateDevArgs(rest[1:])
			if !ok {
				return invalidUsage()
			}
			var res quartz.MigrateDevResult
			res, err = quartz.MigrateDev(ctx, opts)
			if err == nil {
				if res.PlannedPath != "" {
					fmt.Fprintf(out, "Applied new migration at %s.\n", res.PlannedPath)
				} else {
					fmt.Fprintf(out, "Database %q is up to date.\n", res.Database)
				}
				if res.GeneratedPath != "" {
					fmt.Fprintf(out, "Generated Quartz client at %s.\n", res.GeneratedPath)
				}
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
		case "down":
			steps, force, ok := parseDownArgs(rest[1:])
			if !ok {
				return invalidUsage()
			}
			hostPort, dbName, targetErr := quartz.TargetSummary()
			if targetErr != nil {
				err = targetErr
				break
			}
			if !force {
				confirmed, confirmErr := confirmYesNo(in, errOut, interactive,
					fmt.Sprintf("This will roll back the last %d migration(s) in database %q on %s.", steps, dbName, hostPort))
				if confirmErr != nil {
					err = confirmErr
					break
				}
				if !confirmed {
					fmt.Fprintln(errOut, "Aborted.")
					return 1
				}
			}
			var rolled []string
			rolled, err = quartz.RollbackMigrations(ctx, steps)
			if err == nil {
				fmt.Fprintf(out, "Rolled back %d migration(s): %s.\n", len(rolled), strings.Join(rolled, ", "))
			}
		case "reset":
			opts, ok := parseResetArgs(rest[1:])
			if !ok {
				return invalidUsage()
			}
			return runReset(ctx, opts, in, out, errOut, interactive, errPrefix)
		case "diff":
			format, exitCode, ok := parseDiffArgs(rest[1:])
			if !ok {
				return invalidUsage()
			}
			var report quartz.DiffReport
			report, err = quartz.DiffSchema(ctx)
			if err == nil {
				if !report.HasDrift() {
					if format != "sql" {
						fmt.Fprintln(out, "No schema drift detected.")
					}
					return 0
				}
				if format == "sql" {
					if report.PlannedSQL != "" {
						fmt.Fprint(out, report.PlannedSQL)
					} else if report.PlanError != "" {
						fmt.Fprintf(errOut, "%s: %s\n", errPrefix, report.PlanError)
						return 1
					}
				} else {
					for _, item := range report.Items {
						sym := "~"
						if item.Kind == "add" {
							sym = "+"
						} else if item.Kind == "remove" {
							sym = "-"
						}
						fmt.Fprintf(out, "%s %s: %s\n", sym, item.Target, item.Detail)
					}
				}
				if exitCode {
					return 1
				}
			}
		case "resolve":
			name, unapply, ok := parseResolveArgs(rest[1:])
			if !ok {
				return invalidUsage()
			}
			if err = quartz.ResolveMigration(ctx, name, unapply); err == nil {
				if unapply {
					fmt.Fprintf(out, "Removed migration %q from quartz_meta.migrations.\n", name)
				} else {
					fmt.Fprintf(out, "Recorded migration %q as applied.\n", name)
				}
			}
		case "verify":
			offline := false
			if len(rest) == 2 && rest[1] == "--offline" {
				offline = true
			} else if len(rest) != 1 {
				return invalidUsage()
			}
			var res quartz.VerifyResult
			res, err = quartz.VerifyMigrations(ctx, offline)
			if err == nil {
				if res.CheckedDB {
					fmt.Fprintf(out, "Verified %d local migration(s): %d applied, %d pending (checksums match).\n",
						res.LocalCount, res.AppliedCount, res.PendingCount)
				} else {
					fmt.Fprintf(out, "Verified %d local migration(s) offline.\n", res.LocalCount)
				}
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
		fmt.Fprintf(errOut, "%s: %v\n", errPrefix, err)
		return 1
	}
	return 0
}

func runReset(ctx context.Context, opts quartz.ResetOptions, in io.Reader, out, errOut io.Writer, interactive bool, errPrefix string) int {
	hostPort, dbName, err := quartz.TargetSummary()
	if err != nil {
		fmt.Fprintf(errOut, "%s: %v\n", errPrefix, err)
		return 1
	}
	if !opts.Force {
		mode := "DROP and recreate"
		if opts.SchemaOnly {
			mode = "WIPE the current schema and quartz_meta in"
		}
		var confirmed bool
		var confirmErr error
		if opts.Hard {
			migCount, _ := quartz.CountLocalMigrations()
			msg := fmt.Sprintf("HARD RESET will %s database %q on %s AND delete %d local migration(s) before regenerating 0_init.", mode, dbName, hostPort, migCount)
			confirmed, confirmErr = confirmDestructive(in, errOut, interactive, msg, dbName)
		} else {
			msg := fmt.Sprintf("This will %s database %q on %s and re-apply all migrations. All data will be lost.", mode, dbName, hostPort)
			confirmed, confirmErr = confirmYesNo(in, errOut, interactive, msg)
		}
		if confirmErr != nil {
			fmt.Fprintf(errOut, "%s: %v\n", errPrefix, confirmErr)
			return 1
		}
		if !confirmed {
			fmt.Fprintln(errOut, "Aborted.")
			return 1
		}
	}
	res, err := quartz.ResetDatabase(ctx, opts)
	if err != nil {
		fmt.Fprintf(errOut, "%s: %v\n", errPrefix, err)
		return 1
	}
	if opts.Hard {
		fmt.Fprintf(out, "Hard reset database %q (removed %d old migration(s), applied %d fresh migration(s)).\n",
			res.Database, res.RemovedMigrations, res.AppliedMigrations)
	} else {
		fmt.Fprintf(out, "Reset database %q (%d migration(s) applied).\n", res.Database, res.AppliedMigrations)
	}
	if res.Seeded {
		fmt.Fprintf(out, "Seeded database using %s.\n", res.SeedPath)
	}
	if res.GeneratedPath != "" {
		fmt.Fprintf(out, "Generated Quartz client at %s.\n", res.GeneratedPath)
	}
	return 0
}

func confirmDestructive(in io.Reader, errOut io.Writer, interactive bool, warning, expected string) (bool, error) {
	if !interactive {
		return false, errors.New("refusing destructive action in non-interactive mode; re-run with --force to confirm")
	}
	fmt.Fprintf(errOut, "WARNING: %s\nType %q to confirm: ", warning, expected)
	line, err := readLine(in)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(line) == expected, nil
}

func confirmYesNo(in io.Reader, errOut io.Writer, interactive bool, warning string) (bool, error) {
	if !interactive {
		return false, errors.New("refusing destructive action in non-interactive mode; re-run with --force to confirm")
	}
	fmt.Fprintf(errOut, "WARNING: %s\nContinue? [y/N]: ", warning)
	line, err := readLine(in)
	if err != nil {
		return false, err
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes", nil
}

func readLine(in io.Reader) (string, error) {
	reader := bufio.NewReader(in)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return line, nil
}

func parseGlobalDirFlag(args []string) (dir string, rest []string, ok bool) {
	if len(args) == 0 {
		return "", args, true
	}
	if args[0] == "-C" || args[0] == "--dir" {
		if len(args) < 2 || args[1] == "" {
			return "", nil, false
		}
		return args[1], args[2:], true
	}
	if d, cut := strings.CutPrefix(args[0], "--dir="); cut {
		if d == "" {
			return "", nil, false
		}
		return d, args[1:], true
	}
	return "", args, true
}

func parsePlanArgs(args []string) (quartz.PlanOptions, bool) {
	var opts quartz.PlanOptions
	for _, arg := range args {
		switch arg {
		case "--dry-run":
			if opts.DryRun {
				return quartz.PlanOptions{}, false
			}
			opts.DryRun = true
		case "--allow-destructive":
			if opts.AllowDestructive {
				return quartz.PlanOptions{}, false
			}
			opts.AllowDestructive = true
		default:
			if strings.HasPrefix(arg, "-") || opts.Name != "" {
				return quartz.PlanOptions{}, false
			}
			opts.Name = arg
		}
	}
	if opts.DryRun && opts.Name != "" {
		return quartz.PlanOptions{}, false
	}
	if !opts.DryRun && opts.Name == "" {
		return quartz.PlanOptions{}, false
	}
	return opts, true
}

func parseNewMigrationArgs(args []string) (withDown bool, name string, ok bool) {
	for _, arg := range args {
		if arg == "--with-down" {
			if withDown {
				return false, "", false
			}
			withDown = true
			continue
		}
		if strings.HasPrefix(arg, "-") || name != "" {
			return false, "", false
		}
		name = arg
	}
	if name == "" {
		return false, "", false
	}
	return withDown, name, true
}

func parseMigrateDevArgs(args []string) (quartz.MigrateDevOptions, bool) {
	var opts quartz.MigrateDevOptions
	for _, arg := range args {
		switch arg {
		case "--allow-destructive":
			if opts.AllowDestructive {
				return quartz.MigrateDevOptions{}, false
			}
			opts.AllowDestructive = true
		case "--skip-generate":
			if opts.SkipGenerate {
				return quartz.MigrateDevOptions{}, false
			}
			opts.SkipGenerate = true
		default:
			if strings.HasPrefix(arg, "-") || opts.Name != "" {
				return quartz.MigrateDevOptions{}, false
			}
			opts.Name = arg
		}
	}
	return opts, true
}

func parseForceOnlyArgs(args []string) (force bool, ok bool) {
	for _, arg := range args {
		if arg == "--force" || arg == "-f" {
			if force {
				return false, false
			}
			force = true
		} else {
			return false, false
		}
	}
	return force, true
}

func parseResetArgs(args []string) (quartz.ResetOptions, bool) {
	var opts quartz.ResetOptions
	for _, arg := range args {
		switch arg {
		case "--hard":
			if opts.Hard {
				return quartz.ResetOptions{}, false
			}
			opts.Hard = true
		case "--schema-only":
			if opts.SchemaOnly {
				return quartz.ResetOptions{}, false
			}
			opts.SchemaOnly = true
		case "--force", "-f":
			if opts.Force {
				return quartz.ResetOptions{}, false
			}
			opts.Force = true
		case "--skip-seed":
			if opts.SkipSeed {
				return quartz.ResetOptions{}, false
			}
			opts.SkipSeed = true
		case "--skip-generate":
			if opts.SkipGenerate {
				return quartz.ResetOptions{}, false
			}
			opts.SkipGenerate = true
		default:
			return quartz.ResetOptions{}, false
		}
	}
	return opts, true
}

func parseTruncateArgs(args []string) (force bool, tables []string, ok bool) {
	for _, arg := range args {
		if arg == "--force" || arg == "-f" {
			if force {
				return false, nil, false
			}
			force = true
			continue
		}
		if strings.HasPrefix(arg, "-") {
			return false, nil, false
		}
		tables = append(tables, arg)
	}
	return force, tables, true
}

func parseSeedArgs(args []string) (filePath string, ok bool) {
	if len(args) == 0 {
		return "", true
	}
	if len(args) == 1 {
		if f, cut := strings.CutPrefix(args[0], "--file="); cut && f != "" {
			return f, true
		}
		return "", false
	}
	if len(args) == 2 && args[0] == "--file" && args[1] != "" {
		return args[1], true
	}
	return "", false
}

type execCLIOptions struct {
	filePath string
	sql      string
	useStdin bool
	noTx     bool
}

func parseExecArgs(args []string) (execCLIOptions, bool) {
	var opts execCLIOptions
	sources := 0
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--no-tx":
			if opts.noTx {
				return execCLIOptions{}, false
			}
			opts.noTx = true
		case arg == "--stdin":
			opts.useStdin = true
			sources++
		case arg == "--file":
			if i+1 >= len(args) || args[i+1] == "" {
				return execCLIOptions{}, false
			}
			i++
			opts.filePath = args[i]
			sources++
		case strings.HasPrefix(arg, "--file="):
			val := strings.TrimPrefix(arg, "--file=")
			if val == "" {
				return execCLIOptions{}, false
			}
			opts.filePath = val
			sources++
		case arg == "--sql":
			if i+1 >= len(args) || args[i+1] == "" {
				return execCLIOptions{}, false
			}
			i++
			opts.sql = args[i]
			sources++
		case strings.HasPrefix(arg, "--sql="):
			val := strings.TrimPrefix(arg, "--sql=")
			if val == "" {
				return execCLIOptions{}, false
			}
			opts.sql = val
			sources++
		default:
			return execCLIOptions{}, false
		}
	}
	if sources != 1 {
		return execCLIOptions{}, false
	}
	return opts, true
}

func parsePushArgs(args []string) (quartz.PushOptions, bool) {
	var opts quartz.PushOptions
	for _, arg := range args {
		switch arg {
		case "--dry-run":
			if opts.DryRun {
				return quartz.PushOptions{}, false
			}
			opts.DryRun = true
		case "--accept-data-loss":
			if opts.AcceptDataLoss {
				return quartz.PushOptions{}, false
			}
			opts.AcceptDataLoss = true
		default:
			return quartz.PushOptions{}, false
		}
	}
	return opts, true
}

func parseDownArgs(args []string) (steps int, force bool, ok bool) {
	steps = 1
	stepsSet := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--force" || arg == "-f":
			if force {
				return 0, false, false
			}
			force = true
		case arg == "--steps":
			if stepsSet || i+1 >= len(args) {
				return 0, false, false
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n <= 0 {
				return 0, false, false
			}
			steps = n
			stepsSet = true
		case strings.HasPrefix(arg, "--steps="):
			if stepsSet {
				return 0, false, false
			}
			n, err := strconv.Atoi(strings.TrimPrefix(arg, "--steps="))
			if err != nil || n <= 0 {
				return 0, false, false
			}
			steps = n
			stepsSet = true
		default:
			return 0, false, false
		}
	}
	return steps, force, true
}

func parseDiffArgs(args []string) (format string, exitCode bool, ok bool) {
	format = "text"
	formatSet := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--exit-code":
			if exitCode {
				return "", false, false
			}
			exitCode = true
		case arg == "--format":
			if formatSet || i+1 >= len(args) {
				return "", false, false
			}
			i++
			format = args[i]
			formatSet = true
		case strings.HasPrefix(arg, "--format="):
			if formatSet {
				return "", false, false
			}
			format = strings.TrimPrefix(arg, "--format=")
			formatSet = true
		default:
			return "", false, false
		}
	}
	if format != "text" && format != "sql" {
		return "", false, false
	}
	return format, exitCode, true
}

func parseResolveArgs(args []string) (name string, unapply bool, ok bool) {
	if len(args) == 1 {
		if n, cut := strings.CutPrefix(args[0], "--applied="); cut && n != "" {
			return n, false, true
		}
		if n, cut := strings.CutPrefix(args[0], "--unapply="); cut && n != "" {
			return n, true, true
		}
		return "", false, false
	}
	if len(args) == 2 && args[1] != "" {
		switch args[0] {
		case "--applied":
			return args[1], false, true
		case "--unapply":
			return args[1], true, true
		}
	}
	return "", false, false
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
