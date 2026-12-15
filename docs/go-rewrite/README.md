# Go rewrite

Plan for porting Backend from Kotlin/Spring to Go in one push, deploying it to
development in place of the Kotlin image, checking it there and then switching
production. The Go version is also the first step to running Backend on several
hosts (home server and VPS in different data centers) with automatic failover.

This directory is the brief for the agents that do the port:

| File | What it holds |
|---|---|
| [README.md](README.md) | goals, fixed decisions, rules, multi-node and module requirements, waves, definition of done |
| [platform.md](platform.md) | wire behavior every module shares: JSON rules, the error envelope, authentication, headers, rate limits, outbound HTTP, counters |
| [jobs-and-integrations.md](jobs-and-integrations.md) | background jobs, in-process state, external systems, side effects that must not repeat, configuration |
| [features.md](features.md) | feature map, data layer, migrations, tests, the proposed slicing into parallel units |
| [multi-node.md](multi-node.md) | the target scheme for several hosts: data, leader lease, mesh, routing, clients, failover scenarios, single-host deployment |
| [baseline.md](baseline.md) | measured latencies of the Kotlin backend and between the future nodes, the reference for Go and for multi-node |

The Kotlin source stays the authority: where these notes and the code disagree,
the code wins and the note gets fixed.

## Goals

1. Same wire behavior for every released client: routes, status codes, JSON
   shapes, error codes, FCM payloads ([wire compatibility](../contracts/compatibility.md)).
   The golden fixtures in `src/test/resources/contract/` are the reference.
2. Same behavior of background work: schedules, what each job does, and side
   effects in the real world (sport sign-ups, pushes) never happen twice.
3. Same database: the Go version runs on the existing schema plus one
   expand-only migration for the guard (see
   [Cut-over and rollback](#cut-over-and-rollback)), so `platform rollback` to
   the Kotlin image keeps working.
4. Ready for several hosts (see [Multi-node](#multi-node-requirements)).
5. Each feature is a module that can be switched off, and outside services sit
   behind interfaces so a provider can be swapped (see [Modules](#modules)).
6. Simple to deploy on one host: one `docker compose up` with PostgreSQL, a
   short list of required variables, working defaults for the rest, and a
   feature without its keys switched off instead of failing the start
   ([single host](multi-node.md#single-host)). Development runs this way.

Not goals of the port itself: new features, changed responses, switching AI
summaries to another provider, the multi-node infrastructure (Patroni, etcd,
entry nodes). Those come after the cut-over, each as its own change.

## Fixed decisions

Decided before the night so parallel agents do not each pick their own.

| Topic | Decision |
|---|---|
| Language | Go 1.26 (the server's console already uses it) |
| Layout | `go.mod` at the repository root next to the Kotlin build (so `//go:embed` reaches `src/main/resources/db/migration`); `cmd/backend`, `internal/app`, `internal/platform/...`, `internal/wire`, `internal/ports`, `internal/feature/<name>/...`, `internal/testkit`; details and rules in [features.md](features.md#go-layout-fixed-by-wave-0) |
| HTTP | standard `net/http` with `ServeMux` method patterns; middleware as plain `func(http.Handler) http.Handler` |
| Database | `pgx/v5` with `pgxpool`; hand-written SQL in each feature's store package; no ORM, no code generation |
| Migrations | a Flyway-compatible runner in Go (option A in [features.md](features.md#4-migrations)): the same `V*.sql` files, the same `flyway_schema_history` table and checksums, applied future versions ignored. Kotlin and Go then validate each other's history, so rollback stays image-only in both directions. Fallback if the runner is not ready: the Flyway CLI as a one-shot container |
| JSON | `encoding/json` behind one `jsonx` package from wave 0 that reproduces Jackson: nulls written, empty lists `[]`, no trailing newline, no HTML escaping, the time formats per field type, lenient input (unknown keys and trailing content ignored, `08:20` and `...T07:00Z` accepted), case-sensitive keys, null rejected for non-null fields. Every trap is listed in [platform.md](platform.md#traps); no unit encodes JSON on its own |
| Auth | ITMO.ID JWT with `golang-jwt/jwt/v5` and a JWKS cache; connection tokens and the `iw_client` cookie as in [platform.md](platform.md) |
| Push | `firebase.google.com/go/v4/messaging` |
| Logging | `log/slog`, JSON to stdout; no tokens or user data (same rule as now) |
| Config | environment variables with the same names and defaults as `application.properties`; only `DB_URL`, `DB_USER` and `DB_PASSWORD` are required (as in Kotlin today, where the other 39 have defaults), files such as the Firebase key are optional, the startup log lists which features are on and which are off for missing keys |
| Tests | `go test`; PostgreSQL tests with `testcontainers-go`; fixture tests read `src/test/resources/contract/` directly |
| Image | static binary on a distroless or Alpine base; same port 8080 and the same container contract as `stacks/itmowidgets/compose.yaml` |

## Rules for the port

- Port behavior, not structure: internals may be organized differently, wire and
  side effects may not.
- One unit owns its directory; touching another unit's files or the shared
  skeleton goes through the coordinator.
- Never run the Kotlin and the Go backend against the same database at the same
  time: both would run the jobs.
- Never call My ITMO, ISU or FCM with real effects from a test. Tests use fakes;
  manual checks on development are done by the owner.
- Logs carry no tokens or user data; `properties.env` and
  `serviceAccountKey.json` in the repository root are secrets and are never read
  or printed by agents.
- Plain ASCII punctuation in code, comments and docs.

## Multi-node requirements

The target scheme is in [multi-node.md](multi-node.md): every node runs
Backend next to its own PostgreSQL, Patroni picks the primary, and the Backend
next to the primary is the one active instance; the others stay warm. The port
builds in only what the application needs, and all of it must also work on a
single host with no cluster around it:

1. **Leader lease.** Background work (jobs and the startup hooks that do work)
   runs only under a lease in PostgreSQL: a `job_leader` row with the holder, a
   fencing token and `expires_at`, taken only after expiry, renewed every 10 s
   for 30 s. The instance stops its jobs by itself after 20 s without a
   successful renewal, and on SIGTERM it stops jobs and releases the lease.
   Jobs check the lease before every action in the world (a push, a My ITMO
   call, an agent event), not only before writing; writes that start a side
   effect check the fencing token in the same transaction. Details and the
   reasons are in [multi-node.md](multi-node.md#leader-lease).
2. **Leases instead of startup cleanup.** Kotlin clears the leases of reviews
   sync, AI summaries and sheet rules at every start, which is safe only with
   one process. In Go every lease has a holder and an expiry, is renewed by its
   runner, is taken over only when expired and released only `WHERE holder =
   me`. ISU login and My ITMO token refresh lock their `service_credentials`
   row around the rotation.
3. **Local database, warm standby.** Backend connects only to the database of
   its own node (one DSN, as today). It is active only while
   `pg_is_in_recovery()` is false and it holds the lease; otherwise it serves
   health with 503 and runs no jobs, checking again every few seconds. No
   outside hook starts or stops it. Jobs and requests survive a reconnect:
   short transactions, no transaction across HTTP, a failed tick is retried on
   the next one.
4. **Health.** `GET /api/health` (anonymous, cheap): answers 200 only when the
   local database is writable and this instance holds the lease, 503
   otherwise; the body names the node and its role. Caddy on every entry uses
   it to pick the upstream, and clients probe it through each entry to measure
   the whole path. Answers in under 2 s or fails. `GET /api/ready` answers 200
   whenever the process is up and the local database answers, whatever the
   role; deploys wait for it. Migrations run only in the instance that holds
   the lease.
5. **Node identity.** `NODE_NAME` from the environment; every response carries
   `X-Node`.
6. **Client address.** Forwarded headers are trusted only from configured
   proxy networks (`TRUSTED_PROXIES`), since entry nodes sit in front.
7. **State.** Nothing that matters lives only in memory. The in-process state
   listed in [jobs-and-integrations.md](jobs-and-integrations.md#3-in-process-state)
   is either rebuilt at start, kept in the database, or explicitly allowed to
   reset on failover (rate-limit windows, short caches). The sport alternation
   phase is derived from the tick time. The in-memory queue of friendship
   pushes goes away.
8. **Side effects.** Backend only reads from My ITMO; devices and agents book.
   Its own effects in the world are pushes and agent events that start a
   booking, rotations of service credentials, and paid AI calls. The sport
   reservations J2 and J3 are mutually exclusive and run under the lease; the
   attempt key stays the idempotency key. Pushes stay at most once for the
   port; a `push_outbox` is a later change
   ([jobs-and-integrations.md](jobs-and-integrations.md#5-side-effects-that-must-never-happen-twice)).
9. **Start and stop.** Ready in seconds; on SIGTERM stop jobs first, then drain
   requests for up to 20 s.
10. **Host-local dependencies** (the `sheet-analyzer` unix socket and its Codex
    login, the egress proxy for Gemini, the Firebase key,
    `CONNECTIONS_IDENTITY_KEY`) are per node: a module whose dependency is
    absent on this node reports itself unavailable instead of failing the
    start. The identity key must be the same on every node, or clients holding
    the old `kid` break.

## Modules

Each feature is a module with the same shape:

```go
type Module interface {
    Name() string
    Routes(mux *http.ServeMux)
    Jobs() []job.Job // run only by the instance that holds the guard
}
```

- `FEATURE_<NAME>_ENABLED` switches a module off: its routes answer exactly
  like an unknown route does today (security runs before routing: 401 to an
  anonymous caller, 404 `not_found` to an authenticated one, see
  [platform.md](platform.md#unknown-routes-security-runs-before-routing)), so
  no contract change, and its jobs do not run. Jobs check their switch on every
  tick. Sport automation and ISU verification get a switch they lack today.
  Existing switches (`AI_SUMMARY_ENABLED`, `REVIEWS_SYNC_ENABLED`,
  `SHEET_RULES_ENABLED`, `AGENT_ENABLED`, `MCP_ENABLED`) keep their names and
  meaning.
- Outside services sit behind small interfaces owned by the feature: the AI
  summary provider (`Summarizer`, Gemini today), the sheet analyzer, push
  delivery, My ITMO, ISU. A provider is picked by config
  (`AI_SUMMARY_PROVIDER=gemini`); adding another is a new implementation, not a
  change to the feature.
- Budgets, delays and timeouts belong to the provider config, not to the feature
  code.

## Checking parity

1. Unit and PostgreSQL tests per module, written from the Kotlin tests.
2. Fixture tests: every JSON file under `src/test/resources/contract/` is
   produced by the Go wire types from the same sample values.
3. Replay on a local stand: both backends against copies of the same database,
   the same requests, responses compared after normalizing volatile fields.
4. Development: the Go image replaces Kotlin in `itmowidgets-dev`; the owner
   checks the apps and the web against it; jobs run there for real.

## Cut-over and rollback

- Development first; production only after the owner's go-ahead, through the
  usual `release.yml` approval.
- Rollback is `platform rollback itmowidgets`: the only migration the port
  adds is the expand-only `V44` below, and the shared history table lets the
  Kotlin image start on the same schema.
- The tables the guard and the leases need (`job_leader`, holder and expiry
  columns) are one expand-only migration `V44`, written in the shared format,
  so the Kotlin image ignores them.

## Waves

The slicing, sizes and dependencies are in
[features.md](features.md#6-slicing-for-parallel-agents). In short:

| Wave | Units | Blocks |
|---|---|---|
| 0 | 0a runtime (config, DB, migration runner, filter chain, error envelope, `jsonx`, auth, counters, scheduler with the guard, testkit); 0b contracts (`internal/wire`, `internal/ports`, stubs, route-set and package-rule tests) | everything |
| 1 | 10 units in parallel: users+social; devices and clients; credentials+schedule; sport catalog; sport automation; links+sheets; moderation; own reviews; reviews integrations; connections. Start the XL ones (sport automation, reviews integrations, connections) first | wave 2 |
| 2 | admin ops; admin stats; account deletion, real wiring, startup test, Kotlin/Go migration cross-check | the image |
| 3 | not tonight: replay against Kotlin on one database snapshot, then development | |

Nothing starts before wave 0 compiles and its tests pass. Units talk only
through `internal/ports`; a unit that needs a new port method asks the owner of
that port.

## Definition of done

- `go build ./...`, `go vet ./...` and `go test ./...` pass, PostgreSQL tests
  included.
- Every route in `docs/openapi.json` is registered with the same method, path,
  auth rule and status codes.
- Every golden fixture is reproduced.
- Every job from [jobs-and-integrations.md](jobs-and-integrations.md#1-background-jobs)
  exists with the same schedule and runs only under the guard.
- The Go migration runner reproduces the golden checksums, and Kotlin's
  Flyway validates a database migrated by Go.
- `docker compose up` with the bundled PostgreSQL and only the required
  variables starts a working Backend with the optional features off.
- The image starts against a copy of the development database, changing the
  schema only by `V44`, and answers the smoke endpoints from
  [deployment](../ops/deployment.md#environments).
