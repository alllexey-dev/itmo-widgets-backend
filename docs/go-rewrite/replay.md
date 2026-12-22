# Replay stand

A local stand that runs the Kotlin and the Go backend side by side, each on its
own copy of one database snapshot, sends both the same requests and reports
every difference: the status, the error envelope, the body, the headers, the
calls each made to the outside world, and at the end the rows of every table.
It is check 3 of [Checking parity](README.md#checking-parity), and it holds the
rollback rehearsal of [Cut-over and rollback](README.md#cut-over-and-rollback).

| Path | What it is |
|---|---|
| `deploy/replay/stand.sh` | up, run, reset, bench, rehearse, down |
| `deploy/replay/compose.yaml` | the stand: PostgreSQL 17, both backends, the fake, the forwarder |
| `deploy/replay/Dockerfile` | the tool image (the fake and the forwarder) |
| `cmd/replay` | the driver and the two small processes of the stand |
| `internal/replay` | the core: steps, comparison, normalizing, report, coverage, database comparison, bench |
| `internal/replay/scenarios` | the scenarios, one file per feature area |
| `internal/replay/fake` | the fake outside world |

## Running it

Needs Docker (colima works: the script sets `DOCKER_HOST` to its socket when
unset) and Go. The Kotlin side comes from the registry, not from this tree.

```bash
deploy/replay/stand.sh up                     # take the Kotlin jar, build three images, create the databases, wait (3-5 min)
deploy/replay/stand.sh run                    # fresh databases, every scenario, the report (about 30 s)
deploy/replay/stand.sh run -only '^users/'    # some scenarios; the flags after run go to the driver
deploy/replay/stand.sh run --no-reset -only examples -skip-db   # quickest loop while writing a scenario
deploy/replay/stand.sh bench                  # latency of the main routes on both sides
deploy/replay/stand.sh rehearse               # the rollback rehearsal
deploy/replay/stand.sh down                   # containers, network, volume and images gone
```

- The Kotlin side is release `v1.23.1`, the last one in Kotlin. `up` pulls
  `ghcr.io/alllexey-dev/itmo-widgets-backend:v1.23.1` (public, `linux/amd64`,
  about 240 MB), copies `/app/app.jar` out of it and builds an image for this
  machine around that jar on the base the release had
  (`eclipse-temurin:21-jre`), so the JVM runs without emulation on arm64. The
  jar stays in the state directory and is taken again only for another image:
  `REPLAY_KOTLIN_IMAGE=<image> deploy/replay/stand.sh up` compares against
  that one.
- `up --snapshot PATH` starts from a dump instead of an empty database: a
  custom-format dump (`pg_dump -Fc`), a plain SQL file or a `.sql.gz`. It is
  restored once into the `snapshot` database as the application role, and
  every reset copies it twice (`CREATE DATABASE ... TEMPLATE snapshot`). With
  the default `empty`, each backend migrates its own empty database and the run
  compares the two schemas (`pg_dump --schema-only`) and the
  `flyway_schema_history` rows.
- A dump of a real database (development) holds real data and stored upstream
  credentials: restore it only into this stand, whose backends have no route
  out, and write its reports outside the repository (`run -out DIR`). The
  scenario `crawl/existing-users` signs in as every user of the snapshot (the
  fake realm mints a token for any ISU number) and reads every GET operation,
  the ones with path parameters filled from earlier answers; it sends no
  writes and does nothing on `empty`. Scenarios that make up users refuse an
  ISU number the snapshot already has.
- The `sport/` scenarios need the empty snapshot: they load a made-up catalog
  and move the id sequence of `sport_update_logs` to 1000, and a dump of a real
  database already has a catalog and a longer log, so the catalog load fails
  on both sides (a unique violation) and every wait for it runs to its
  timeout. On a dump, run the rest:
  `run -settle 65s -only '^(admin|app|auth|clients|connections|crawl|credentials|devices|examples|links|moderation|platform|reviews|schedule|sheets|social|users)/'`.
  Such a run leaves differences that come from the data of the dump and not
  from the code: the order of the current auto queues (platform.md, "Current
  auto and free queues"), the My ITMO counters and the moment of the token
  refresh while the stored credential is refused by the fake and after a
  scenario removes it (platform.md, "Sport catalog without a My ITMO
  credential"), and the duration of a failed catalog run.
- Several stands run at once: the Compose project is `iwb-replay-<directory of
  the checkout>` unless `--project NAME` (or `REPLAY_PROJECT`) says otherwise,
  and the five published ports are `REPLAY_PORT_BASE` + 0..4 on 127.0.0.1
  (default derived from the project name; `up --port-base N` picks them).
  `stand.sh env` prints them.
- The state of a stand is `.replay/<project>/` in the checkout (git ignores it):
  `stand.env`, the stand CA, the realm key, the JVM trust store, the Kotlin jar and
  `reports/<time>/` with `reports/latest` pointing at the last one.
- `run` resets first (both backends stopped, both databases copied fresh, both
  started, waited for). `--no-reset` runs against what is there; the in-memory
  state of the backends (rate-limit windows, key cache) then carries over.
- `run -settle 65s` waits before reading the databases, then stops both
  backends gracefully (each writes its pending daily counters on shutdown),
  reads, and starts them again, so the daily counters (`stats_daily`, written
  once a minute on each side's own phase) are compared too and the last
  minute of counts is on both sides; without it that table is skipped with a
  note.
- The driver needs no rebuild of anything: it runs on the host with `go run`.
  A change of the fake (a new canned answer) needs `stand.sh rebuild-fake`, a
  change of the Go backend `stand.sh rebuild-go` (the next `run` resets the
  databases as usual).

## What the stand is

```
host:  driver (go run ./cmd/replay) --> 127.0.0.1:<base+0..4>
                                            |
       network "outer" ............ fwd (forwarder)
       network "inner", internal ..... |-- kotlin  (the jar of release v1.23.1)
         (no gateway: no route out)    |-- go      (deploy/go/Dockerfile)
                                       |-- db      (postgres:17: kotlin, go, snapshot, rehearsal)
                                       |-- fake    (id.itmo.ru, my.itmo.ru, isu.ifmo.ru, ... resolve here)
                                       `-- rehearsal (only during the rehearsal)
```

- Both backends run what production ran (Go its image, Kotlin the released
  jar on the release's base image) with production variables only:
  `DB_URL`, `DB_USER`, `DB_PASSWORD` and `CONNECTIONS_IDENTITY_KEY` (one stand
  key for both, so identity tokens and pairings work); Go also `NODE_NAME`.
  Nothing tells them they are on a stand.
- No route out: the inner network is `internal`, so a mistake can never reach
  My ITMO, ISU, ITMO.ID or FCM. The hosts the backends call are network
  aliases of the fake, which serves TLS with a certificate of the stand CA. The
  backends trust that CA and nothing else: the Go image gets it as its CA
  bundle (`/etc/ssl/certs/ca-certificates.crt`), the JVM as its `cacerts` (a
  PKCS12 store without a password, as the JDK's own). So both verify ITMO.ID
  tokens against `https://id.itmo.ru/...` as in production, and the fake realm
  signs with the issuer `https://id.itmo.ru/auth/realms/itmo`; no setting of
  either backend changed.
- The fake answers the realm's key set, the canned answers in code and the
  stubs a scenario sets; every other call is refused (503) and logged at WARN.
  It records every call with the side that made it (it resolves the service
  names, trusting a mapping for a second only: a restart may swap the two
  backends' addresses); each step lists the calls of both sides, and differing calls are the
  class `outbound`. Key set fetches are left out of that comparison.
- The forwarder publishes the two backends, the database (superuser
  `postgres`/`replay`), the fake's control API and the rehearsal backend on
  127.0.0.1.

## Friendship event history

Kotlin `v1.23.1` copied friend requests and acceptances into a live
`friends:read` agent's log. Go now sends only the device push. Two scenarios
compare retained history rather than expecting this old write on both sides:

- `connections/events` seeds the same synthetic pending friendship and
  historical event, then a queued sport event. It still compares the
  payload, cursor, replay, gaps, superseded waits and scope filtering.
- `social/friendship-events` reads friends before the first heartbeat,
  narrows to sport and checks that the historical row is hidden while
  its cursor advances. The account deletion also removes that history.

No comparison exception is needed. Go's `TestStartupEndToEnd` covers both
pushes with live agents and no new events. `TestAgentOverHTTP` verifies
that an actual sport append wakes a parked poll without waiting for the
next scheduler tick.

## Reading the report

`reports/<time>/report.md` is for a person, `report.json` for tools (every step
with both raw answers, every outside call, the coverage). The run prints the
summary and exits 1 when a difference is neither accepted nor soft.

Classes of differences:

| Class | What differs |
|---|---|
| `status` | the HTTP status |
| `error` | `error.code` or `error.message` of the envelope |
| `body` | any other part of the body: types strict, `null` and absent different, arrays in order, numbers by their literal (`1` and `1.0` differ) |
| `header` | any response header except `Date`, `X-Node` (Go only, on purpose), `Content-Length`, `Transfer-Encoding`, `Connection`, `Keep-Alive`; `Set-Cookie` per cookie and attribute |
| `key-order` | the order of object keys or cookie attributes; soft, never fails a run |
| `outbound` | the calls a step made to the outside world |
| `db` | rows of a table at the end: rows one side has more of |
| `schema` | `pg_dump --schema-only` lines or `flyway_schema_history` rows (empty snapshot) |
| `scenario` | the scenario's own expectation (`Want`) failed on both sides, or a capture found nothing: the step did not test what it meant to |
| `transport` | the request failed on one side |

Normalizing, before comparing, never by blanket rewriting of the raw bodies
(which the report keeps):

- UUIDs compare by label: the ordinal of first appearance per side over the
  whole run (`<uuid#3>`), or an anchor (in the databases every user id is
  `<user 100001>` on both sides). Inside strings too, so "User not found with
  ID: ..." compares.
- Date-times compare equal when they are the same text, or when both were made
  during the stand's life, have the same shape (digits, fraction length, zone)
  and are within 2 minutes. A different offset is "offset differs", the same
  instant written differently "fraction grouping differs", a different
  fraction length of two near-now values "precision differs near now", any
  other shape "format differs"; a time on one side and `null` on the other is
  a difference.
- Opaque values compare equal when both sides match the same rule: connection
  tokens (`iwc_...`), JWTs, `data.claimSecret`, pairing codes at `data.code`.
  `AddOpaque` adds rules by JSON path and value pattern.
- In the databases the columns of `IgnoredColumns` (hashes of random tokens,
  pairing codes, Flyway's `installed_on` and `execution_time`) are dropped, a
  UUID the responses never showed stays raw when the other database has it too
  (rows of the snapshot) and is `<uuid?>` otherwise, and the format of a stored
  date-time is ignored (PostgreSQL prints the fraction without trailing zeros);
  rows that match one to one must still be within the tolerance. The columns
  of `OpaqueColumns` compare only as null or not: `teacher_summaries`
  `input_hash` and `content_hash` cover the ids of the synced review copies,
  random UUIDs of each side (a stand artifact, not a difference of the port). The duration
  of a sport refresh is dropped, and `stats_daily` rows of `http_ms` are summed
  over their latency bucket: which bucket a request lands in is the speed of
  the side.
- An outside call counts against a step only when it came while that side's
  request was in flight; the calls of background jobs are listed apart as
  "between steps (background)".
- Calls to `AsyncHosts` (FCM: both backends send a push after the commit, on a
  thread of their own) are not compared per step: whether one lands inside a
  step's window or just after it is the timing of that thread. They are
  compared per scenario, in or between steps, as a multiset per side; the end
  of a scenario waits up to 3 s for the two counts to meet, and a push only one
  side sends shows as a step "async calls of the scenario" (class `outbound`).
- `stats_daily` `http` and `http_ms` rows are compared without the driver's own
  unrecorded requests: the polls of `Await` (each side is polled until its job
  got there, so the number of polls is the speed of its job). The runner counts
  them per side, day, route group and class and takes them out of that side's
  rows; the report's note line lists them. A poll count above a row is a `db`
  difference (the backend counted fewer answers than it gave).

Known differences (`replay.Accept`, in `known.go`, `known_<area>.go` and
`admin_known.go` of `internal/replay/scenarios/`)
are the ones `platform.md` lists and a scenario actually hit; each names its
row. The report shows them apart from the new ones. A difference that should be
accepted but is not in `platform.md` stays new until `platform.md` lists it.

Open differences: none of the generic edges today. The unusual paths, an
`Accept` without JSON, the empty `Accept-Patch` of OPTIONS and the clock
precision are rows of `platform.md` ("Go differences") and accepted in
`scenarios/known.go`. The precision row is accepted for two values with the
same offset that are equal once Kotlin's is truncated to microseconds, and for
two near-now values whose fraction lengths differ, Go's at most 6 digits, when
neither value shows a grouping the other's cannot write; a real difference above
a microsecond of a stored value still shows, and a different grouping of the fraction of one
field (`.120Z` against `.12Z`, an Instant against an OffsetDateTime) or a
different offset for the same instant stays a hard difference. The grouping is
remembered per operation and JSON path over the run, so a field is reported as
soon as each side has shown a value only one style can write (a fraction of 3,
6 or 9 digits ending in 0 is grouped, one of any other length trimmed).

Left open by design: a few `http` and `http_ms` rows of `stats_daily`. A
request answered differently by decision (`platform.md`, row "HTTP counters of
requests that differ by decision") is counted in another group or status class,
or not at all, but the database comparison sees one row per day, group and
class with the total of the whole run, so no `Known` entry can accept just those
requests: any entry on these rows would also hide a real miscount. Instead the
steps that move a count are listed here; in a full run on the empty snapshot
the differing rows are exactly their sum (checked per scenario with
`-only` runs and per request with a stop of both backends around one request):

| Step | Kotlin counts | Go counts |
|---|---|---|
| app/version #17 health, #18 ready | `other` 4xx each (401) | nothing (the probes run before the counter) |
| auth/edges #11 `/api/users/me/data;x=1` | `users` 4xx | `other` 4xx |
| auth/edges #14 `/api/users/me%2Fdata` | nothing (Tomcat) | `users` 4xx |
| auth/edges #38 `Accept: application/xml`, platform/http #41 `Accept: text/html` | `users` 4xx each (406) | `users` 2xx each |
| platform/http #23 TRACE | nothing (Tomcat) | `other` 4xx |
| platform/http #45 header of 9 KiB, #47 URL of 9 KiB | nothing (Tomcat 400) | `app` 2xx each |
| platform/http #48 bearer of 9 KiB | nothing (Tomcat 400) | `users` 4xx |
| platform/bodies #22 deep nesting, #28 unknown charset | `users` 4xx each | `users` 2xx each |
| platform/bodies #25 null in a list body | `sport` 5xx | `sport` 4xx |
| schedule/privacy #56 a Russian date | `schedule` 2xx | `schedule` 4xx |
| social/edges #7, #8 an ISU with a space | `users` 2xx each | `users` 4xx each |
| sport/bookings #16 sync with a null element | `sport` 2xx | `sport` 4xx |

Kotlin minus Go: `app` 2xx -2, `users` 2xx -2, `users` 4xx +1, `schedule` 2xx
+1 and 4xx -1, `sport` 2xx +1, 4xx -2, 5xx +1; `other` nets to 0 (+2 -1 -1).
In `http_ms` (summed over buckets): `app` -2, `users` -1. Anything else in
these rows is new. Requests both sides count the same way are not listed
(the unusual paths `//`, `./`, `..`, `%3B`, `%25` are `other` 4xx on both; an
unusual or lower-case method `other` 4xx on both, 400 against 405; a header
over 64 KiB counted by neither).

Coverage maps every request to its operation of `docs/openapi.json` and lists
the operations no step touched, and, apart, those no step got a 2xx for on both
sides (the auth matrix touches every operation, mostly with answers that fail).

## Adding a scenario

A file per feature area in `internal/replay/scenarios/`, registering in
`init()`; scenario names are `<area>/<what>`. Copy `examples.go`:

```go
package scenarios

import "github.com/alllexey-dev/itmo-widgets-backend/internal/replay"

func init() {
	replay.Register(replay.Scenario{Name: "friends/request-and-accept", Run: friendRequest})
}

func friendRequest(s *replay.S) {
	alice, bob := s.User(320001), s.User(320002) // made-up ISU numbers, a range of your own per file
	alice.Enroll()                               // PUT consent + PUT id-token, as compared steps
	bob.Enroll()
	s.Step("alice asks bob", replay.Req{Method: "POST", Path: "/api/friends/320002/request", Auth: alice.Bearer(), Want: 200})
	s.Step("bob accepts", replay.Req{Method: "POST", Path: "/api/friends/320001/accept", Auth: bob.Bearer(), Want: 200})
}
```

- `Req`: `Method`, `Path` (with the query), `Auth`, `JSON` (marshaled) or
  `Body` (raw), `ContentType` / `NoContentType`, `Header`, `Want` (the status
  you expect on both sides; leave 0 for a probe of an edge), `Op` when the path
  alone does not name the operation.
- Per-side values: ids differ between the sides. `Step(...).Capture("linkId",
  "data.id")` keeps each side's value; `{{linkId}}` in a later path, header,
  body or JSON string is replaced per side. `CaptureCookie`, `S.Set`, `S.Get`
  for the rest.
- Credentials: `alice.Bearer()` (a fresh ITMO.ID access token, signed in an
  hour ago), `FreshBearer()` (recent sign-in), `ExpiredBearer()`,
  `WrongKeyBearer()`, `BearerWith(label, edit)` for any claim change,
  `IDToken(edit)` for `PUT /api/users/me/id-token`; `replay.Anonymous`,
  `RawAuthorization`. Connected clients: `alice.ConnectWeb("web")` returns the
  `iw_client` cookie (writes need `.WithHeader("X-Web-Request", "1")`),
  `ConnectAgent(name, scopes)` and `ConnectMCP(name, scopes)` return the
  connection token as a bearer; each pairing runs as compared steps.
- Outside answers: a canned answer for every run goes into the service's file
  in `internal/replay/fake/` (`myitmo_sport.go`, `isu_reviews.go`, `fcm.go`,
  `gemini.go`, `reviews_project.go`) with `fake.Handle(host, method,
  pattern, handler)` (then `stand.sh rebuild-fake`); `X-Replay-Side` tells the
  handler which backend called. A stub for one scenario: `POST /_stand/stubs`
  on the fake's control API with `{"host","method","path","status","body",
  "side","times"}`.
- A difference that `platform.md` lists: `replay.Accept(replay.Known{...})`
  in a `known_<area>.go` with the row as `Reason`. Its fields narrow it (class,
  operation, scenario, step name, where, both values, note; `*` matches any
  run of characters).
- Users and data of one scenario must not depend on another: scenarios run in
  name order on one database, and one may be run alone with `-only`.
- Rate limits are per process and survive `--no-reset` (pairing: 10 open
  challenges per client address in 10 minutes; agents 60 requests a minute).

## The bench

`stand.sh bench [-rounds 50] [-warmup 10] [-c 8]` signs a user in on both sides,
warms up, then times the read routes of [probe.sh](probe.sh) and the top routes
of [baseline.md](baseline.md) that need no outside answer (also
`POST /api/schedule/lessons/sync` with one lesson and `PUT
/api/users/me/id-token`), one side at a time: the rounds sequentially, then the
same number by concurrent workers. It prints p50, p95 and p99 per route and side
and `docker stats` of both containers before and after. The numbers are of the
stand (colima, both backends on one VM, no TLS, no Caddy), so compare the two
columns, not with production.

## The rollback rehearsal

`stand.sh rehearse` takes an empty scratch database `rehearsal` twice:

1. Go first: Go migrates and answers the smoke checks, stops; Kotlin starts on
   it (Flyway validates the history Go wrote), answers, stops; Go starts again
   and migrates nothing.
2. Kotlin first: Kotlin migrates; Go starts and applies what Kotlin's Flyway did
   not (nothing, the scripts are the same); Kotlin again.

Both images run as the one Compose service `rehearsal`, so they can never run on
that database at once; the script also refuses to start one while a rehearsal
container exists. The smoke checks are those of
[deployment](../ops/deployment.md#environments), then a sign-in (consent,
id-token) and reading the profiles of the users the earlier steps (the other
image) wrote. The script prints the migration lines of each log (Flyway's
`Successfully validated`, `Successfully applied`, `up to date`; Go's
`bootstrap: migrated ...` and `instance is active ... migrationsApplied`) and
the row count of `flyway_schema_history` after each step; the full logs are in
`.replay/<project>/rehearsal-*.log`.

## What it does not cover

- Only what the scenarios send: every feature area has its file in
  `internal/replay/scenarios`, but not every operation gets a 2xx (the report
  lists those).
- Outside answers are the canned ones of `internal/replay/fake` (My ITMO sport,
  ISU, Reviews, Gemini, FCM) and the stubs of a scenario; any other outside
  call is refused. Reviews sync and AI summaries run only with
  `REPLAY_REVIEWS_SYNC=true` and `REPLAY_AI_SUMMARY=true`.
- Background jobs run on both sides on their own schedules; a scenario that
  depends on a job's effect has to wait for it, and the database comparison may
  catch a job half way.
- Timing: requests go one at a time, Kotlin first; races and concurrency are
  not compared.
- The JVM warms up during the run; latencies in the report are per step, the
  bench is for numbers.
