# The Go image and the single host

What wave 2 built for running the Go Backend: the image, a stack for one host
with its own PostgreSQL, the variables file, and what has to change in the
running deployment at the cut-over. Since the cut-over change,
`deploy/compose.yaml`, `deliver.yml` and [deployment](../ops/deployment.md)
describe the Go image; `deploy/Dockerfile` is the image of the frozen Kotlin
reference, which nothing deploys. The switch itself is the
[cut-over runbook](../ops/go-cutover.md).

| File | What it is |
|---|---|
| `deploy/go/Dockerfile` | the Go image |
| `.dockerignore` | the context filter of that image (the build context is the repository root) |
| `deploy/go/compose.yaml` | the single-host stack: Backend and PostgreSQL 17 |
| `deploy/go/.env.example` | every variable the Go Backend reads, by feature, with its default |
| `deploy/postgres/002-local-superuser.sh` | keeps the superuser of the single-host database off the network |

## The image

```bash
docker build -f deploy/go/Dockerfile -t itmo-widgets-backend:go .
```

- Two stages: `golang:1.26-alpine` (the version of `go.mod`) builds
  `./cmd/backend` with `CGO_ENABLED=0`, `-trimpath` and `-ldflags='-s -w'`
  into a static binary of about 42 MB; `alpine:3.22` runs it. The image is
  about 51 MB unpacked, 17 MB compressed.
- Alpine has the CA bundle for outbound TLS (My ITMO, ISU, FCM, Gemini) and a
  shell for looking around in a running container. The binary needs no tool
  of the base: the healthcheck is its own `backend healthcheck`, and time
  zones are embedded (`internal/platform/clock` imports `time/tzdata`), so
  `Europe/Moscow` works without zoneinfo. The runtime stage can therefore
  become `gcr.io/distroless/static`, or `scratch` with the CA bundle copied
  in; only the compose healthcheck, which chains two probes through a shell,
  would change with it.
- The build context is the repository root, because `go.mod`,
  `migrations.go` and the embedded `src/main/resources/db/migration` live
  there. The root `.dockerignore` lets through only those and `cmd/`,
  `internal/`, so `properties.env` and `serviceAccountKey.json` never reach
  the builder. It is a root file and not `Dockerfile.dockerignore` because
  the legacy builder reads only the root one. The Kotlin image keeps `deploy/`
  as its context and `deploy/.dockerignore`.
- The container contract of the Kotlin image: port 8080, user `10001:10001`
  (the read-only Firebase key and the sheet-analyzer socket group are set up
  for that uid), SIGTERM as the stop signal, the same environment variable
  names, the Firebase key at `FIREBASE_KEY_PATH` and the analyzer socket at
  `SHEET_ANALYZER_SOCKET`, wherever they are mounted. `DB_URL` accepts the
  JDBC form the current `.env` files use.
- `HEALTHCHECK` is `backend healthcheck`, which asks `GET /api/ready` on
  `127.0.0.1:${SERVER_PORT:-8080}` and exits 0 on 200: healthy while
  the process is up and its database answers, whatever the role, so a warm
  standby counts as healthy, as deploys need
  ([multi-node.md](multi-node.md#deploy)).
- The root file system can be read-only: the binary writes nothing.

## The single host

```bash
cd deploy/go
cp .env.example .env      # set DB_PASSWORD
docker compose up -d --build
```

- `database`: `postgres:17` on a named volume, not published on the host.
  `001-app-role.sh` (shared with the Kotlin stack) creates the application
  role, which owns the schema; `002-local-superuser.sh` rejects the
  superuser on every TCP connection. The superuser gets the application
  password so that no fourth variable is required, and can log in only
  inside the container: `docker compose exec database psql -U postgres -d
  itmowidgets`.
- `backend`: built from the repository, published on
  `127.0.0.1:${BACKEND_HOST_PORT:-8080}`, every variable of `.env` passed
  through `env_file`, so a variable works by being in the file and Compose
  repeats no defaults. Read-only root, all capabilities dropped,
  `no-new-privileges`.
- `stop_grace_period: 60s`: the shutdown order of
  [multi-node.md](multi-node.md#shutdown) is bounded by about 45 s.
- The healthcheck runs `backend healthcheck` and then `backend healthcheck
  -health` (`/api/ready`, then `/api/health`): healthy means
  the database answers and this instance is active (it holds the lease and
  has run the migrations). On one host the only instance is always active.
- A directory of its own (`deploy/go/`), because Compose reads `.env` from
  the directory of the compose file and `deploy/.env` belongs to the server
  stacks' template `deploy/compose.yaml` and the local database.
- The Firebase key and the analyzer socket are commented examples in the
  compose file; Gemini needs a proxy (`GEMINI_PROXY_HOST`) the stack does not
  bring.

With nothing but the three database variables the start log has one line per
module: `module on` for sixteen of them and `module off` with its reason for
`reviews_sync`, `ai_summary` and `sheets` (`REVIEWS_SYNC_ENABLED=false` and
the like), plus `push: Firebase is not configured; pushes are logged, not
sent` and `connection identity is off: no signing key`. The first start then
logs `bootstrap: migrated a schema without the leader lease` with
`applied: 43` (V1-V44 without V23), `leader lease taken`, `instance is
active`, and once `Sport catalog is idle: no My ITMO credential is stored`.
Nothing is logged at WARN or ERROR, and nothing more until a request or a
credential arrives. A restart on the same volume migrates nothing.

## The variables file

`deploy/go/.env.example` lists every variable `internal/platform/config`
reads, grouped by feature: the three required ones first with working
values except the password, every other one commented out with its default.
Names and defaults are those of `application.properties`; Go adds
`NODE_NAME`, `SERVER_PORT`, `DB_MAX_CONNS`, `TRUSTED_PROXIES`,
`AI_SUMMARY_PROVIDER` and the `FEATURE_<NAME>_ENABLED` switches. The stack's
own variables (`COMPOSE_PROJECT_NAME`, `POSTGRES_DB`, `POSTGRES_IMAGE`,
`BACKEND_IMAGE`, `BACKEND_BIND`, `BACKEND_HOST_PORT`) are in it too.

## At the cut-over

The plan as wave 2 wrote it. The cut-over change carried it out with these
corrections (the server's edits are in the
[runbook](../ops/go-cutover.md#server-changes)):

- The server's stack files are not plain copies of `deploy/compose.yaml`: they
  add `JAVA_TOOL_OPTIONS`, `MALLOC_ARENA_MAX`, the analyzer socket mount and
  `group_add`, have no `gemini-proxy` sidecar (the shared `egress` stack joins
  the `gemini` network) and pass no `CONNECTIONS_IDENTITY_KEY`.
- `JAVA_TOOL_OPTIONS` and `MALLOC_ARENA_MAX` stay on the server while
  `platform rollback` can return to Kotlin; the Go binary reads neither.
- Nothing Go-only goes into the stack files while Kotlin is a rollback target:
  no `read_only: true` (the JVM writes to `/tmp`), no compose healthcheck
  through `backend healthcheck`, and `SMOKE_URLS` stays `version-info`, which
  Go answers as soon as it listens, before it is active; the owner checks
  `/api/health` after a deploy instead.
- `cap_drop: [ALL]` and `no-new-privileges` were added; the Kotlin image runs
  with them as well. `NODE_NAME` is required (`home-dev`, `home`).
- `deliver.yml` does not run `./gradlew build`: the Kotlin reference is checked
  on pull requests only.

The plan for `deploy/compose.yaml` (and the server's copies in
`itmowidgets-dev` and `itmowidgets`):

- `backend.build` points at the Go image: `context: ..`,
  `dockerfile: deploy/go/Dockerfile` (only for local builds; the server pulls
  `BACKEND_IMAGE`).
- Add `stop_grace_period: 60s` to `backend`. Today the file sets none, so
  Docker's 10 s applies, which would cut the Go drain and the last counter
  flush.
- Add `NODE_NAME` per environment (for example `home-dev`), or the `X-Node`
  header and the lease holder carry the container id.
- Optionally `read_only: true`, `cap_drop: [ALL]` and `no-new-privileges`
  as in the single-host stack.
- The comment "Exactly one replica by design" no longer holds: a second
  replica would be a warm standby. Keep one replica until the multi-node work.
- Everything else stays: the variables, the Firebase key mount, the analyzer
  socket mount and `group_add`, `gemini-proxy`, the networks, the uid.

`.github/workflows/deliver.yml`:

- Replace the Java setup, `./gradlew build` and "Stage the jar" with
  `actions/setup-go` (`go-version-file: go.mod`), `go vet ./...` and
  `go test ./...` (the PostgreSQL tests need Docker, which `ubuntu-latest`
  has). Whether `./gradlew build` keeps running as a check of the Kotlin
  reference until it is deleted is the owner's call.
- The build step uses `context: .` and `file: deploy/go/Dockerfile`. The
  image name and the `sha-<12 hex>` tag stay, so `platform deploy`,
  `platform history` and `platform rollback` treat Kotlin and Go images alike.

`.github/workflows/release.yml` needs no change: it re-tags the image
`deliver.yml` tested and deploys it, whatever the image holds.

`platform deploy` waits for `GET /api/app/version-info` 200, which the Go
image answers too. For several nodes it should wait for `GET /api/ready`
instead ([multi-node.md](multi-node.md#deploy)).

Rollback stays `platform rollback`: the Kotlin image validates the history
the Go runner writes and ignores `V44`.

## Checked on a copy of the development database

The last item of the definition of done, run on 2026-12-17 with the commands
of the [runbook](../ops/go-cutover.md#the-copy-check-and-the-rollback-rehearsal),
on a laptop instead of the server: a dump of `itmowidgets-dev` (67 tables, 42
history rows, the newest `V43`) restored into a scratch PostgreSQL 17 with the
same role, on a Docker network without a way out, and this image started
with `DB_URL`, `DB_USER`, `DB_PASSWORD` and `NODE_NAME`, no seeds or keys,
all capabilities dropped.

- The bootstrap applied only `V44`: `bootstrap: migrated a schema without the
  leader lease` with `applied: 1`, then `leader lease taken` and `instance is
  active`; healthy within a second. `flyway_schema_history` gained exactly
  one row (`V44__job_leader.sql`, checksum 747923740), and the schema differs
  from the dump only by `job_leader` and the three pairs of lease columns.
- `GET /api/app/version-info` answered byte for byte what the Kotlin image of
  development answered at that moment; `/api/health` and `/api/ready` 200,
  protected routes 401.
- The copy holds a stored My ITMO credential, so the sport catalog jobs ran
  and failed for lack of a route: `Sport dictionaries failed`, `Sport catalog
  failed category=NETWORK` and `Sport limits failed`, each with
  `TRANSPORT_FAILED`, at ERROR. Nothing else at WARN or ERROR.
- The rollback: after Go was stopped (exit 0, the lease released), the image
  development ran (`sha-a94f74c0e7dc`, which has no `V44`) started on the
  same copy with the JVM options of the server and the same dropped
  capabilities: `Successfully validated 43 migrations`, the warning that the
  schema version 44 is newer than its latest migration, `No migration
  necessary`, `Started`; `version-info` 200, `/api/users/me` 401. Then Go
  again: the lease with fencing token 2, `migrationsApplied: 0`, the history
  unchanged. The two never ran on the copy at once.

That image is amd64 only and took 108 s to start under emulation, which says
nothing about the server.
