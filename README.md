# poker

`git worktree`, for Docker.

> **Status: early.** Worktree environments, hostname routing and `shared` databases work. `fork` and `dedicated` databases, and `localhost` / `host.docker.internal` interception, are not built yet. See the [roadmap](#roadmap).

[![poker demo: two branches running side by side, each at its own URL](docs/demo.gif)](docs/demo.mp4)

## The problem

`git worktree` lets you check out several branches side by side. But if your app runs on Docker Compose, those checkouts still fight over the same ports, container names and database. Run a migration on a feature branch and you've broken `main`.

poker gives each worktree its own running copy of your app, with its own hostname and, if you want, its own data.

## Try it

You need Go 1.24+, git and Docker with Compose v2.

```sh
go build -o poker ./cmd/poker   # in a clone of this repo
```

Add a `poker.yaml` next to your `compose.yaml`:

```yaml
project: myapp
expose:
  web: 3000          # service: port it listens on inside the container
copy: [.env]         # untracked files to copy into new worktrees
databases:
  app:
    service: postgres
    mode: shared     # the only mode implemented so far
```

Then:

```sh
poker up                  # main, at http://myapp.poker.localhost
poker add feature-auth    # http://feature-auth.myapp.poker.localhost
poker ls
poker rm feature-auth     # removes containers, volumes and the worktree; keeps the branch
```

If something else is using port 80, run `POKER_PORT=8088 poker up`. poker remembers the port.

Current limitations:

- Host `ports` are dropped for per-worktree services, and all of them join a single network. Custom networks and `network_mode` aren't supported.
- `poker rm` deletes the environment's own named volumes, and ignored files inside a worktree that poker created. It never deletes shared services' data.

Tests: `go test ./...`, and `e2e/poker.sh` for the full run against Docker.

## Where this is going

The full CLI, including database modes that are not built yet:

```sh
poker add feature-auth                      # worktree + containers + database
poker add ui-tweaks --db app=shared         # same, but use main's data
poker add pg18-upgrade --db app=dedicated   # same, but with its own Postgres
poker ls                                    # environments, status, URLs, db modes
poker rm feature-auth                       # tear it all down
```

Each environment is reachable by hostname:

```
myapp.poker.localhost                        # main
feature-auth.myapp.poker.localhost           # a branch
api.feature-auth.myapp.poker.localhost       # a specific service on that branch
```

The pattern is `[service.][branch.]project.poker.localhost`. Leaving out the service gets you the default one (usually `web`), and leaving out the branch gets you main.

## Design

poker is written in Go. It drives `git` and `docker compose`, and runs one shared proxy per machine, since all projects share port 80 and the `poker.localhost` suffix.

```
one per machine
┌──────────────────────┐
│ poker proxy          │
│  - HTTP by hostname  │
│  - PG db rewriting   │
└──────────┬───────────┘
           │
one per project                 per worktree
┌──────────┴───────────┐        ┌─────────────────────┐
│ postgres             │◀──────▶│ web, api, worker    │
│  - myapp             │        │ + localhost sidecars│
│  - myapp_feature_auth│        │ own network         │
└──────────────────────┘        └─────────────────────┘
```

Services are either **per-worktree** (your code) or **shared** (infrastructure). poker generates the Compose config for each environment and never modifies your compose file.

### Networking

| App connects to | How it's handled |
|---|---|
| `api:8080` (service name) | Works as is: each environment has its own network |
| `localhost:8080` | A sidecar in the container's network namespace forwards to the right service |
| `host.docker.internal:5432` | The name is overridden to point at the poker proxy |
| A hostname from your machine | The poker proxy routes HTTP on the `Host` header |

Some tools don't resolve `*.localhost`, so a local DNS entry may be needed. Raw TCP has no `Host` header, so database access from the host will use a published port or a command like `poker psql`.

### Databases

Each database runs in one of three modes:

| Mode | Instance | Data | Good for | On `poker rm` |
|---|---|---|---|---|
| `shared` | Same | Same | Reference data, caches, branches that don't touch the schema | Nothing is deleted |
| `fork` | Same | Own database, copied from a base | Most feature work, anything with migrations | The forked database is dropped |
| `dedicated` | Own | Own | Version upgrades, extension or config changes | Container and volume are removed |

For `fork` on Postgres, poker creates a database from a template (`CREATE DATABASE ... TEMPLATE ...`). The proxy rewrites the database name in the connection's startup message, so the app keeps connecting to `myapp` and lands in `myapp_feature_auth`. No app config changes.

### Configuration

```yaml
# poker.yaml
databases:
  app:
    service: postgres
    name: myapp
    mode: fork
  analytics:
    service: postgres
    name: analytics
    mode: shared
  cache:
    service: redis
    mode: shared
```

### Safety rules

- `fork` is the default where it's supported, so a branch doesn't write into main's data by accident.
- `poker rm` never deletes shared data. The mode is recorded when the environment is created, so editing `poker.yaml` later can't change what gets deleted.
- `poker ls` shows each database's mode, since a migration against a `shared` database affects main.

## Roadmap

- [x] Prototype the Postgres rewriting proxy (`cmd/pgproxy`, tested against Postgres 17 with and without PgBouncer by `e2e/run.sh`)
- [x] Worktrees, per-environment networks, hostname routing, `shared` databases
- [ ] `fork` mode for Postgres, by wiring the proxy into `poker add`
- [ ] `localhost` and `host.docker.internal` interception
- [ ] `dedicated` mode
- [ ] Adopting data from an existing Compose volume
- [ ] Lifecycle commands: `stop`, `start`, `reset`, `prune`
- [ ] Later: other database engines, copy-on-write forks for large databases

## License

[MIT](LICENSE)
