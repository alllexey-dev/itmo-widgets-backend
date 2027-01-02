# Development

Backend is the Go program under `cmd/` and `internal/` ([architecture](architecture.md)).

The [coach booking pilot](../tools/coachverifier/README.md) exercises the Go
policy and an isolated Rust worker through a local HTTP/2 test server.
The module is outside `cmd/backend` and the image. No public route or
[production review rule](decisions/0037-sport-teacher-reviews.md) changed.

## Prerequisites

- Go at the version of the `go` line of `go.mod` (CI reads it from there).
- A Docker engine, for the local database and for the tests (testcontainers-go).
  Docker Desktop works as is. With colima, point the tools at its socket and
  turn off Ryuk (the container of a test process stops and removes itself ten
  seconds after that process is gone):

  ```bash
  export DOCKER_HOST=unix://$HOME/.colima/default/docker.sock
  export TESTCONTAINERS_RYUK_DISABLED=true
  ```

## Build and tests

```bash
gofmt -l cmd internal migrations   # must print nothing
go build ./...
go vet ./...
go test ./...
```

`go test ./...` runs every test: unit, handler, security, golden and
PostgreSQL tests, the startup tests over fakes of every outside system, the
route-set test against `docs/openapi.json` and the package rules
(`internal/archtest`). The PostgreSQL ones start one disposable
`postgres:17-alpine` container per test process; they need Docker, not
`deploy/.env`, credentials or the network. Without Docker they fail; they are
never skipped. CI runs the same four commands (job `go` of `ci.yml`, and
`deliver.yml` before it builds the image).

One package or test: `go test ./internal/feature/push/ -run '<pattern>'`.

The golden fixtures in `contract/` and `docs/openapi.json` are checked, not
generated, by the tests; they change only with an intended wire change, by
hand and in the same pull request
([wire compatibility](contracts/compatibility.md)).

## Sport queues

The sport queues (auto-sign, free places, sections, the forecast) are a closed
module: the `sport_automation` package lives in a private repository and is not
needed to build or run Backend.

- Without it, everything above works as is. `internal/feature/sport/noqueue`
  stands in: the queue routes are 404, nobody has pending entries, the rest of
  sport (catalog, bookings, friends' bookings) works.
- With access to it, clone it into `internal/feature/sport/queue` (ignored by
  git here) and add the build tag:

  ```bash
  git clone https://github.com/alllexey-dev/itmo-widgets-sport.git internal/feature/sport/queue
  go vet -tags sportqueue ./... && go test -tags sportqueue ./...
  ```

  The package is part of this Go module, so it imports `internal/` like any
  other feature and keeps the [package rules](architecture.md).

`deploy/sport-queue.ref` names the commit of the private repository that
`deliver.yml` builds into the deployed image. The queue tables, their
migrations, the wire types, the ports and `docs/contracts/sport-automation.md`
stay here: a change of them goes to this repository first.

## Running locally

1. Start a local PostgreSQL 17 on `127.0.0.1:55432`:

   ```bash
   umask 077
   cp deploy/.env.example deploy/.env   # set POSTGRES_ADMIN_PASSWORD and DB_PASSWORD; .env is ignored by git
   docker compose --env-file deploy/.env -p itmowidgets-local -f deploy/compose.local.yaml up -d --wait
   ```

   The first start creates the database and the application role
   (`deploy/postgres/001-app-role.sh`). Stop with `down`; `down -v` deletes
   the data.

2. Run Backend against it; it creates the schema on the first start:

   ```bash
   DB_URL=jdbc:postgresql://localhost:55432/itmowidgets DB_USER=itmowidgets \
   DB_PASSWORD="$(sed -n 's/^DB_PASSWORD=//p' deploy/.env)" go run ./cmd/backend
   ```

   `DB_URL` (JDBC or `postgres://` form), `DB_USER` and `DB_PASSWORD` are
   required. Every other setting, `FIREBASE_KEY_PATH` included, has a default
   in `internal/platform/config`; `deploy/go/.env.example` lists them all. Do
   not source the whole `deploy/.env`, it holds the development server's
   settings. The log is JSON on stdout: one line per module saying whether it
   is on, then `instance is active` once it holds the leader lease and has
   migrated.

Backend with its own database in containers, the way one host runs it, is
`deploy/go/compose.yaml` ([image](go-rewrite/image.md#the-single-host)).

The server listens on port 8080 (`SERVER_PORT`); `GET /api/app/version-info`
and `GET /api/health` answer without authentication. Every other route needs
an ITMO.ID access token (checked against the `id.itmo.ru` keys) of an enrolled
user, or a connection token ([connected clients](contracts/connections.md)).

## What is off without credentials

| Missing | Effect |
|---|---|
| Firebase key (`FIREBASE_KEY_PATH` unset or empty) | no Firebase; push messages are logged as not sent instead of delivered |
| My ITMO technical token (`MY_ITMO_REFRESH_TOKEN` seed, empty `service_credentials` row) | the sport catalog stays idle and says so once in the log; sport queues and teacher names in the web admin have no fresh data |
| ISU cookie (`ISU_KEYCLOAK_IDENTITY`) | teacher reviews stay unchecked against ISU; pending flow links wait for moderators |
| AI provider (`AI_SUMMARY_ENABLED=false`, the default) | no AI summaries |
| `REVIEWS_SYNC_ENABLED=false` (the default) | no copy of reviews from the Reviews project |

HTTP keeps working in every case. The seeds and how they are stored are in
[service credentials](ops/service-credentials.md). Use a technical account,
never your own token.

## The Kotlin implementation

Backend was a Kotlin/Spring Boot application until it was ported to Go. Its
last release is the tag `v1.23.1`: the sources are in the git history
(`git show v1.23.1:src/main/kotlin/...`), the image is
`ghcr.io/alllexey-dev/itmo-widgets-backend:v1.23.1`. The tree holds no Kotlin
and no Gradle build since. The [replay stand](go-rewrite/replay.md) still runs
that image next to the Go one and compares their answers.

What its tests did and nothing here does any more:

- `docs/openapi.json` was generated from the Kotlin controllers and the golden
  fixtures were recorded from them. Both are now edited by hand; the tests pin
  the route set and the JSON of the wire types, not the schemas of the
  document.
- `compatCore120Test` and `compatCore170Test` checked that released Core 1.2.0
  and 1.7.0 decode the golden fixtures, as installed apps do. The fixtures
  those suites read are unchanged; a change of an existing fixture is the
  thing to review by hand ([wire compatibility](contracts/compatibility.md)).
