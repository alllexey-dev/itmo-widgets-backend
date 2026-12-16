# Architecture

Backend is one Go program, split by feature into modules. A change to one
feature stays inside its directory; code that every feature uses lives in
`internal/platform`. The module shape, the switches and the list of the 19
modules are in [the Go rewrite](go-rewrite/README.md#modules); the layout was
fixed in [features](go-rewrite/features.md#go-layout-fixed-by-wave-0).

`src/` holds the Kotlin/Spring Boot implementation Backend was ported from, as
a frozen reference until production has run Go for a while: fixes go to Go,
and Kotlin changes only where the reference itself was wrong. Its
`src/main/resources/db/migration/` (the migrations, embedded by
`migrations.go`) and `src/test/resources/contract/` (the golden fixtures) are
shared by both and stay the source of truth.

## Package map

| Package | Owns |
|---|---|
| `cmd/backend` | `main`: reads the configuration, builds the app and runs it until SIGTERM; `backend healthcheck`, the image's health probe |
| `internal/app` | the composition root: builds every module from the configuration (`modules.go`, one `wire_<module>.go` per module), registers the ones that are on, composes the HTTP chain, runs the server, the scheduler, the leader lease, the migrations and the ordered shutdown |
| `internal/feature/<module>` | one module: its routes, jobs, recording hooks, services and SQL stores. `sport/catalog` (`sport`) and `sport/queue` (`sport_automation`) are separate modules, and so are `reviews`, `reviews/isu` (`isu_verification`), `reviews/sync` (`reviews_sync`) and `reviews/summary` (`ai_summary`); `admin` has the halves `admin/ops` and `admin/stats` |
| `internal/wire` | every type Backend exchanges with clients: response and request bodies, wire enums, FCM payloads, one file per feature they come from |
| `internal/ports` | the interfaces one feature offers the others; a feature never imports another feature |
| `internal/platform/config` | the environment variables, their defaults and checks |
| `internal/platform/db` | the pgx pool and the transaction helpers (`InTx`, `InNewTx`); the transaction travels in the context |
| `internal/platform/migrate` | the Flyway-compatible migration runner ([database](ops/database.md#migrations)) |
| `internal/platform/leader` | the leader lease (`job_leader`) that decides which instance runs the jobs |
| `internal/platform/sched` | the background jobs: cron (Europe/Moscow) or fixed delay, Leader or Local scope |
| `internal/platform/health` | `X-Node` on every response, `GET /api/health` and `GET /api/ready` |
| `internal/platform/httpx` | the router over `net/http`'s `ServeMux`, handlers that return errors, request readers, the middlewares that are not about credentials |
| `internal/platform/auth` | who the caller is: the ITMO.ID JWT and its JWKS, connection tokens and the `iw_client` cookie, which routes are anonymous, the freshness rule of admin and moderation routes |
| `internal/platform/jsonx` | the one JSON codec, which writes and reads what Jackson did ([platform](go-rewrite/platform.md#1-json-serialization)) |
| `internal/platform/apierr` | the envelope `ApiResponse`, the error codes and the errors services return |
| `internal/platform/outbound` | the one HTTP client for calls to other services: timeouts, body limit, redirect policy, redacted failure texts |
| `internal/platform/ratelimit` | in-memory fixed-window counters per key |
| `internal/platform/metrics` | the daily counters ([server statistics](contracts/server-statistics.md)), their flush into `stats_daily` and the HTTP figures |
| `internal/platform/stats` | what every statistics answer shares: the requested Moscow days, daily series, the feature-use rows features register |
| `internal/platform/audit` | writes `admin_audit` |
| `internal/platform/client` | the `X-Client` and `X-App-Version` request headers |
| `internal/platform/clock` | the one source of time |
| `internal/platform/module` | the module interface and its optional hooks |
| `internal/archtest` | the package-rule test |
| `internal/testkit` | for tests only: `pgtest` (a real PostgreSQL per test process), `apitest` (modules under the real security chain), `contract` (the golden fixtures), `fakes`, `clock` |

## Rules

- A handler decodes the request, calls its service and encodes the answer; it
  does not run SQL, check privacy or build rows.
- `internal/wire` holds only what goes over the wire. A value that never
  leaves Backend lives in its feature.
- A feature uses another feature only through `internal/ports`; only
  `internal/app` and `cmd` import feature packages.
- `internal/platform` knows no feature.
- Time comes from the injected `clock.Clock`, never `time.Now()`.
- Request handling makes no upstream I/O inside a transaction, and no
  transaction stays open across an HTTP call.
- Privacy and authorization are decided in services and covered by the
  security tests; see [Privacy](contracts/privacy.md).
- Jobs run only on the instance that holds the leader lease (Leader scope, the
  default), and an action in the world (a push, a My ITMO call, an agent event)
  checks the lease first ([multi-node](go-rewrite/multi-node.md#leader-lease)).

`internal/archtest` checks the import rules by parsing the imports of every
non-test file, so it needs no build: a feature imports only `internal/ports`,
`internal/wire`, `internal/platform/...` and its own packages; `platform`
imports nothing else of the module but the root package; `wire` imports only
`platform`; `ports` only `wire` and `platform`; only the test kit and tests
import the test kit. It runs with `go test ./...`.

## Where things go

| Adding | Goes to |
|---|---|
| a route | the module's `Routes` in `internal/feature/<module>`; every route needs a credential unless `internal/platform/auth` lists it as anonymous; an allowed and a denied test (the module's `security_test.go` or handler tests over `internal/testkit/apitest`); the operation in `docs/openapi.json`, which the route-set test (`internal/app/routes_test.go`) compares with the registered routes |
| a response or request type | `internal/wire`, following [Wire compatibility](contracts/compatibility.md); a route used by released apps also gets a golden fixture in `src/test/resources/contract/` and a golden test in its module |
| an FCM payload | `internal/wire/fcm.go` or the sending feature's file in `internal/wire`, with a fixture in `src/test/resources/contract/fcm/` |
| a call into another feature | a method on the provider's interface in `internal/ports`, implemented by the provider and bound in its `internal/app/wire_<module>.go` |
| SQL | the store of the module that owns the table; a statement names its columns |
| a statistics figure | the SQL in the store of the module that owns the counted tables, offered through `internal/ports`; a feature-use row is registered by that module; `admin/stats` only authorizes, resolves the period, zero-fills, composes and maps ([admin](contracts/admin.md#statistics)) |
| a background job | the module's `Jobs`, named `<module>.<job>`; Leader scope unless it only touches this process |
| a migration | `src/main/resources/db/migration/V<n>__*.sql`, the next free number; see [Database](ops/database.md#migrations) |
| a configuration variable | `internal/platform/config`, with a default, documented in the feature's page under `docs/ops` or `docs/contracts` and in `deploy/go/.env.example` |
| a test | next to the code (`*_test.go`); PostgreSQL through `internal/testkit/pgtest`, never a stand-in for the database |
