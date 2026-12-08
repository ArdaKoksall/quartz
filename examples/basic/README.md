# Basic PostgreSQL example

## Run in GoLand

1. Open the Quartz repository root as the project. If this directory has no `.env`, copy `.env.example` to `.env` using the Project pane.
2. Open `examples/basic/compose.yaml` and click the Run icon beside `postgres`. If prompted, configure the local Docker connection. Wait for PostgreSQL to become healthy in the Services window.
3. Select **Quartz Init** in the Run menu and run it to create the database and tables.
4. Select **Quartz Panel** and run it. Click the address in the Run window to open the panel in your browser.

Run **Quartz Create User**, **Quartz Edit User**, or **Quartz Delete User** from the GoLand Run menu. Each configuration prompts for its arguments. The create action prints the new user's ID. Use that ID to edit or delete the same user.

The example imports the generated `quartzgen` client in `main.go`. After editing `quartz/schema.quartz`, run **Quartz Generate** in GoLand to regenerate the client. Apply the corresponding schema changes to PostgreSQL before using the regenerated code.

To browse the data inside the IDE, open **View → Tool Windows → Database** and add a PostgreSQL data source. Use `127.0.0.1` for the host, `55432` for the port, `quartz_example` for the database, and `quartz` for the user. The example password is `quartz_example`.

Use the GoLand Stop button to stop the panel. Stop the PostgreSQL service from the Services window.

## Run from a terminal

From the repository root, run these commands with Go and Docker Compose installed.

```sh
cd examples/basic
test -f .env || cp .env.example .env
docker compose up -d --wait
go run ../.. init
```

`go run ../.. init` builds the current Go source from the repository root while using this directory’s `.env`, `config.quartz`, and `quartz/schema.quartz`. Quartz creates the `quartz_example` database and its `User` table. Inspect the migration in `quartz/migrations/0_init/` or check the table directly.

From `examples/basic`, regenerate the client and try the example commands. Use the ID printed by `create` in the following commands.

```sh
go run ../.. generate
go run . create alice@example.test
go run . find 1
go run . edit 1 alice.updated@example.test
go run . delete 1
```

```sh
docker compose exec postgres psql -U quartz -d quartz_example -c '\d "User"'
```

Run `go run ../.. panel` from this directory, then open [127.0.0.1:5556](http://127.0.0.1:5556) to browse the database. Press `Ctrl+C` to stop the panel.

To try migration planning, add a nullable field such as `String? nickname` to `User`. Run `go run ../.. migrate plan add_nickname`, review the drafted SQL, and run `go run ../.. migrate apply`. Regenerate the client after updating the database.

Run `docker compose down` to stop PostgreSQL. Docker keeps the database in the example's named volume for later runs.
