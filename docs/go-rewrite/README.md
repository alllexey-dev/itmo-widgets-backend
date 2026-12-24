# Go rewrite

The record of porting Backend from Kotlin/Spring to Go. The port is done:
production has run the Go image since v1.24.0 (2026-12-18). It was also the
first step to running Backend on several hosts (home server and VPS in
different data centers) with automatic failover, which is still ahead
([multi-node.md](multi-node.md)). The rules, waves and definition of done below
are those of the port, kept as history:

| File | What it holds |
|---|---|
| [README.md](README.md) | goals, fixed decisions, rules, multi-node and module requirements, waves, definition of done |
| [platform.md](platform.md) | wire behavior every module shares: JSON rules, the error envelope, authentication, headers, rate limits, outbound HTTP, counters |
| [jobs-and-integrations.md](jobs-and-integrations.md) | background jobs, in-process state, external systems, side effects that must not repeat, configuration |
| [features.md](features.md) | feature map, data layer, migrations, tests, the proposed slicing into parallel units |
| [multi-node.md](multi-node.md) | the target scheme for several hosts: data, leader lease, mesh, routing, clients, failover scenarios, single-host deployment |
| [image.md](image.md) | the Go image, the single-host stack with its variables file, and what changes in the deployment at the cut-over |
| [baseline.md](baseline.md) | measured latencies of the Kotlin backend and between the future nodes, the reference for Go and for multi-node |

The port is done and the tree holds no Kotlin. The Kotlin code these notes
cite is the tag `v1.23.1`, the last Kotlin release: paths under `src/` in
[platform.md](platform.md), [jobs-and-integrations.md](jobs-and-integrations.md)
and [features.md](features.md) are paths in that tag
(`git show v1.23.1:<path>`). The migrations and the golden fixtures moved to
`migrations/` and `contract/`. Where these notes and that code disagree, the
code wins and the note gets fixed.

## Goals

1. Same wire behavior for every released client: routes, status codes, JSON
   shapes, error codes, FCM payloads ([wire compatibility](../contracts/compatibility.md)).
   The golden fixtures in `contract/` are the reference.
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
| Layout | `go.mod` at the repository root; `migrations/` holds the scripts and the Go package that embeds them; `cmd/backend`, `internal/app`, `internal/platform/...`, `internal/wire`, `internal/ports`, `internal/feature/<name>/...`, `internal/testkit`; details and rules in [features.md](features.md#go-layout-fixed-by-wave-0) |
| HTTP | standard `net/http` with `ServeMux` method patterns; middleware as plain `func(http.Handler) http.Handler` |
| Database | `pgx/v5` with `pgxpool`; hand-written SQL in each feature's store package; no ORM, no code generation |
| Migrations | a Flyway-compatible runner in Go (option A in [features.md](features.md#4-migrations)): the same `V*.sql` files, the same `flyway_schema_history` table and checksums, applied future versions ignored. Kotlin and Go then validate each other's history, so rollback stays image-only in both directions. Only the active instance migrates, on taking the leader lease ([multi-node.md](multi-node.md#migrations)) |
| JSON | `encoding/json` behind one `jsonx` package from wave 0 that reproduces Jackson: nulls written, empty lists `[]`, no trailing newline, no HTML escaping, the time formats per field type, lenient input (unknown keys and trailing content ignored, `08:20` and `...T07:00Z` accepted), case-sensitive keys, null rejected for non-null fields. Every trap is listed in [platform.md](platform.md#traps), the deliberate differences (UUIDs, enum ordinals, `Int` width, map key order) in [platform.md](platform.md#go-differences); no unit encodes JSON on its own |
| Auth | ITMO.ID JWT with `golang-jwt/jwt/v5` and a JWKS cache; connection tokens and the `iw_client` cookie as in [platform.md](platform.md) |
| Push | `firebase.google.com/go/v4/messaging` |
| Logging | `log/slog`, JSON to stdout; no tokens or user data (same rule as now) |
| Config | environment variables with the same names and defaults as `application.properties`; only `DB_URL`, `DB_USER` and `DB_PASSWORD` are required (as in Kotlin today, where the other 39 have defaults), files such as the Firebase key are optional, the startup log lists which modules are on and which are off. Go adds `NODE_NAME`, `TRUSTED_PROXIES`, `DB_MAX_CONNS`, `SERVER_PORT` and `FEATURE_<NAME>_ENABLED`, all with defaults ([multi-node.md](multi-node.md#configuration)) |
| Tests | `go test`; PostgreSQL tests with `testcontainers-go`; fixture tests read `contract/` directly |
| Image | static binary on a distroless or Alpine base; same port 8080 and the same container contract as `stacks/itmowidgets/compose.yaml` |

## Rules for the port

- Port behavior, not structure: internals may be organized differently, wire and
  side effects may not. The Kotlin code is the specification of what a feature
  does, not a model of how to lay it out:
  - frozen: what a released client or the database can see. Request and response
    JSON, statuses and error codes, the order of the auth checks (it decides 401
    or 404), push payloads, rate-limit windows, the schema and the shared Flyway
    history;
  - free: everything inside. A feature is written as normal Go (handler, service,
    store; SQL for the queries it needs, not entity by entity). Kotlin class
    names are kept only for wire types. Accidental complexity is dropped while
    porting: the `running_since` flags become leases, the recording filters
    become hooks, home-made executors become scheduler jobs, a port that copies
    a repository call by call becomes one coarser view;
  - not ported: accidents of the JVM and of Spring that no client depends on,
    such as `java.util.UUID.fromString` leniency, UTF-16 string lengths, JDK
    class names in error texts, Jackson enum ordinals. Go's ordinary behavior is
    used instead and the difference is listed in
    [platform.md](platform.md#go-differences);
  - a change of behavior is never part of the port: it gets its own issue after
    the cut-over, so the replay in wave 3 compares like with like.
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

1. **Leader lease.** Background work (jobs and the startup runs that do work)
   runs only under a lease in PostgreSQL: a `job_leader` row with the holder, a
   fencing token and `expires_at`, taken only after expiry, renewed every 10 s
   for 30 s. The instance stops its jobs by itself after 20 s without a
   successful renewal, and on SIGTERM it stops jobs and releases the lease.
   Jobs check the lease in memory (`Held`) before every action in the world (a
   push, a My ITMO call, an agent event), not only before writing; the
   transaction that records the decision to act calls `Fence`, which checks the
   holder and the fencing token in the row. Details and the reasons are in
   [multi-node.md](multi-node.md#leader-lease).
2. **Leases instead of startup cleanup.** Kotlin clears the leases of reviews
   sync, AI summaries and sheet rules at every start, which is safe only with
   one process. In Go every lease has a holder and an expiry, is renewed by its
   runner, is taken over only when expired and released only `WHERE holder =
   me`. ISU login and My ITMO token refresh rotate their `service_credentials`
   value under a guard: a session advisory lock around the upstream call (no
   transaction stays open across it), then a short transaction that stores the
   new value only while the row still holds the one that was used.
3. **Local database, warm standby.** Backend connects only to the database of
   its own node (one DSN, as today). It is active only while it holds the
   lease, `pg_is_in_recovery()` was false at its last look, and it has run the
   migrations in this term of the lease; otherwise it answers health with 503
   and runs no Leader jobs. A standby looks at the row every 3 s. No outside
   hook starts or stops it. Jobs and requests survive a reconnect: short
   transactions, no transaction across HTTP, a failed tick is retried on the
   next one.
4. **Health.** `GET /api/health` (anonymous, reads memory only, so it answers
   at once): 200 `{"status":"active","node":"<NODE_NAME>"}` only on the active
   instance, 503 `{"status":"standby",...}` elsewhere and from the moment
   shutdown begins. Caddy on every entry uses it to pick the upstream, and
   clients probe it through each entry to measure the whole path.
   `GET /api/ready` is 200 `{"status":"ready",...}` whenever the process is up
   and the local database answers a ping within 2 s, whatever the role (also
   during shutdown), else 503 `{"status":"unavailable",...}`; deploys wait for
   it. Exact rules in [multi-node.md](multi-node.md#health-and-readiness).
5. **Migrations.** Only the active instance migrates: on taking the lease,
   before it reports active and before any Leader job fires. A database older
   than `V44` (no `job_leader`) is bootstrapped by a primary first, under the
   runner's advisory lock; a standby never migrates; a history that does not
   match the scripts stops the process
   ([multi-node.md](multi-node.md#migrations)).
6. **Node identity.** `NODE_NAME` from the environment (default: the host
   name); every response carries `X-Node`.
7. **Client address.** Forwarded headers are trusted only from configured
   proxy networks (`TRUSTED_PROXIES`, default loopback and the site-local
   ranges Kotlin trusts), since entry nodes sit in front.
8. **State.** Nothing that matters lives only in memory. The in-process state
   listed in [jobs-and-integrations.md](jobs-and-integrations.md#3-in-process-state)
   is either rebuilt at start, kept in the database, or explicitly allowed to
   reset on failover (rate-limit windows, short caches). The sport alternation
   phase is derived from the tick time. The in-memory queue of friendship
   pushes goes away.
9. **Side effects.** Backend only reads from My ITMO; devices and agents book.
   Its own effects in the world are pushes and agent events that start a
   booking, rotations of service credentials, and paid AI calls. The sport
   reservations J2 and J3 are mutually exclusive and run under the lease; the
   attempt key stays the idempotency key. Pushes stay at most once for the
   port; a `push_outbox` is a later change
   ([jobs-and-integrations.md](jobs-and-integrations.md#5-side-effects-that-must-never-happen-twice)).
10. **Start and stop.** Ready in seconds. On SIGTERM: health 503, jobs stop
    (up to 10 s), the lease is released, requests drain (up to 20 s), the
    counters are flushed one last time, the pool closes. The bounds add up to
    about 45 s, so the container's stop grace period must be at least that
    ([multi-node.md](multi-node.md#shutdown)).
11. **Host-local dependencies** (the `sheet-analyzer` unix socket and its Codex
    login, the egress proxy for Gemini, the Firebase key,
    `CONNECTIONS_IDENTITY_KEY`) are per node: a module whose dependency is
    absent on this node reports itself unavailable instead of failing the
    start. The identity key must be the same on every node, or clients holding
    the old `kid` break.

## Modules

Each feature is a module (`internal/platform/module`) with the same shape:

```go
type Module interface {
    Name() string             // lower snake case; also the switch name
    Routes(r *httpx.Router)   // registers its routes
    Jobs() []sched.Job        // Scope Leader (the zero value) unless a job says Local
}
```

Two optional interfaces: `HookProvider` (`Hooks() []httpx.Hook`, the recording
hooks that run after authentication: client versions, client activity, active
weeks) and `OwnSwitch` (`Switch() string`, below). `internal/app` builds every
module from the configuration, registers the ones that are on and composes the
HTTP chain around their routes; a feature package never imports `internal/app`.

- `FEATURE_<NAME>_ENABLED=false` switches a module off. A module that is off
  registers no routes, no jobs and no hooks: its routes answer exactly like an
  unknown route does today (security runs before routing: 401 to an anonymous
  caller, 404 `not_found` to an authenticated one, see
  [platform.md](platform.md#unknown-routes-security-runs-before-routing)), so
  no contract change, and its jobs never fire. The configuration is read once
  at start, so there is no per-tick check: a switch changes on the next start.
  Sport automation and ISU verification get a switch they lack today.
- `AI_SUMMARY_ENABLED`, `REVIEWS_SYNC_ENABLED` and `SHEET_RULES_ENABLED` are the
  switches of the `ai_summary`, `reviews_sync` and `sheets` modules
  (`OwnSwitch`) and keep their Kotlin meaning: the module is always registered,
  its routes stay and answer as Kotlin does with the switch off, its jobs do
  nothing. There is no `FEATURE_` variable for them: one that is set is ignored
  with a warning. `AGENT_ENABLED` and `MCP_ENABLED` stay settings of the
  connections module.
- A `FEATURE_<NAME>_ENABLED` whose name matches no module (a typo such as
  `FEATURE_USER_ENABLED`) is logged as a warning at start.
- Outside services sit behind small interfaces owned by the feature: the AI
  summary provider (`Summarizer`: `gemini`, the default, or `host`, which
  production and development use), the sheet analyzer, push delivery, My ITMO,
  ISU. A provider is picked by config (`AI_SUMMARY_PROVIDER`,
  [AI summaries](../ops/ai-summaries.md#providers)); adding another is a new
  implementation, not a change to the feature.
- Budgets, delays and timeouts belong to the provider config, not to the feature
  code.

The 21 modules, in build order (`internal/app/modules.go`; a provider before
its consumers, admin last). Each has its own `internal/app/wire_<name>.go`.

| Module | Directory | Package | Switch |
|---|---|---|---|
| `app` | `internal/feature/app` | `app` | `FEATURE_APP_ENABLED` |
| `push` | `internal/feature/push` | `push` | `FEATURE_PUSH_ENABLED` |
| `clients` | `internal/feature/clients` | `clients` | `FEATURE_CLIENTS_ENABLED` |
| `activity` | `internal/feature/activity` | `activity` | `FEATURE_ACTIVITY_ENABLED` |
| `credentials` | `internal/feature/credentials` | `credentials` | `FEATURE_CREDENTIALS_ENABLED` |
| `schedule` | `internal/feature/schedule` | `schedule` | `FEATURE_SCHEDULE_ENABLED` |
| `users` | `internal/feature/users` | `users` | `FEATURE_USERS_ENABLED` |
| `social` | `internal/feature/social` | `social` | `FEATURE_SOCIAL_ENABLED` |
| `connections` | `internal/feature/connections` | `connections` | `FEATURE_CONNECTIONS_ENABLED` |
| `services` | `internal/feature/services` | `services` | `FEATURE_SERVICES_ENABLED` |
| `moderation` | `internal/feature/moderation` | `moderation` | `FEATURE_MODERATION_ENABLED` |
| `sport` | `internal/feature/sport/catalog` | `catalog` | `FEATURE_SPORT_ENABLED` |
| `isu_verification` | `internal/feature/reviews/isu` | `isu` | `FEATURE_ISU_VERIFICATION_ENABLED` |
| `reviews_sync` | `internal/feature/reviews/sync` | `reviewsync` | `REVIEWS_SYNC_ENABLED` (own) |
| `ai_summary` | `internal/feature/reviews/summary` | `summary` | `AI_SUMMARY_ENABLED` (own) |
| `links` | `internal/feature/links` | `links` | `FEATURE_LINKS_ENABLED` |
| `sheets` | `internal/feature/sheets` | `sheets` | `SHEET_RULES_ENABLED` (own) |
| `reviews` | `internal/feature/reviews` | `reviews` | `FEATURE_REVIEWS_ENABLED` |
| `sport_automation` | `internal/feature/sport/queue` | `queue` | `FEATURE_SPORT_AUTOMATION_ENABLED` |
| `recap` | `internal/feature/recap` | `recap` | `FEATURE_RECAP_ENABLED` |
| `admin` | `internal/feature/admin` | `admin` | `FEATURE_ADMIN_ENABLED` |

## Checking parity

1. Unit and PostgreSQL tests per module, written from the Kotlin tests.
2. Fixture tests: every JSON file under `contract/` is
   produced by the Go wire types from the same sample values.
3. Replay on a local stand: both backends against copies of the same database,
   the same requests, responses compared after normalizing volatile fields.
   The stand, the driver and how to add a scenario are in [replay.md](replay.md).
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
| 3 | done: replay against Kotlin on one database snapshot, then development and production | |

Wave 0 is in place: it compiles and its tests pass
([features.md](features.md#wave-0-skeleton)). Units talk only
through `internal/ports`; a unit that needs a new port method asks the owner of
that port.

Wave 1 is in place: the ten units are merged, every non-admin route except
`DELETE /api/users/me` is registered and every job of the features exists.
What it left for wave 2 is listed in
[features.md](features.md#wave-1-features-10-agents-in-parallel); what the
modules do differently from Kotlin is in
[platform.md](platform.md#feature-differences).

Wave 2 is in place: admin in two halves, account deletion, the wiring of the
real modules with stand-ins for a module that is off, the startup test over
fakes of every outside system, the image and the single-host stack
([image.md](image.md)). All operations of `docs/openapi.json` (130 then) are
registered and the route-set test is strict.

Wave 3 has the replay stand ([replay.md](replay.md)) and the cut-over change
([runbook](../ops/go-cutover.md)). The two checks of the definition of done
that wave 2 left open are closed. The stand's rollback rehearsal starts Go,
then Kotlin, then Go again on an empty database (and the other way round):
nothing is migrated twice and the history stays at 43 rows. On a copy of the
development database the image applies only `V44`, and the Kotlin image
development runs starts on the database the Go binary migrated
([image.md](image.md#checked-on-a-copy-of-the-development-database)).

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
