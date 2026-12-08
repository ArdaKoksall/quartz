# Contributing to Quartz

Use Go 1.27 or later for the CLI. PostgreSQL 17 and Docker Compose are used by the example and PostgreSQL test job. Use Node.js 24 and npm for the VS Code package.

| Path | Responsibility |
| --- | --- |
| `main.go` | CLI command dispatch and output |
| `internal/quartz` | Workspace files, schema parsing, migration planning and history, Go generation, and panel data |
| `internal/quartz/panel` | Embedded read-only database panel |
| `examples/basic` | Runnable PostgreSQL workspace and generated client |
| `editors/goland`, `editors/vscode` | Independent editor packages that share the Quartz artwork |

## Verify a change

```sh
go test ./...
go vet ./...
go generate ./examples/basic
git diff -- examples/basic/quartzgen/client.go
```

Format modified Go files with `gofmt`. If the generator changes, commit the regenerated example client with the template change.

To run the PostgreSQL tests locally, start the example's PostgreSQL container and set the administrative URL for the test process. The tests create and remove their own temporary databases.

```sh
docker compose -f examples/basic/compose.yaml up -d --wait
QUARTZ_TEST_DATABASE_URL='postgres://quartz:quartz_example@127.0.0.1:55432/postgres?sslmode=disable' go test -race ./...
```

```sh
cd editors/vscode
npm ci
npm test
npm run package
```

For a pull request, describe the user-facing behavior, how you verified it, and any migration or generated-code impact. Keep schema, editor grammar, and examples aligned when changing the language.

See [Releasing](docs/releasing.md) for packaging and tag checks.
