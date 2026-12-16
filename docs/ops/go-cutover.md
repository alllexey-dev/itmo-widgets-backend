# Go cut-over runbook

How the Go image replaces the Kotlin one: development first, production after
the owner's go-ahead. Written to be followed line by line. Background:
[the Go rewrite](../go-rewrite/README.md#cut-over-and-rollback) and
[the image](../go-rewrite/image.md).

What does not change: the image name `ghcr.io/alllexey-dev/itmo-widgets-backend`,
the `sha-<12 hex>` and `v<version>` tags, `platform deploy`, `platform history`,
`platform rollback`, `release.yml`, the database, the routes and the JSON. What
changes: `deliver.yml` builds and tests Go and builds `deploy/go/Dockerfile`;
the server's `compose.yaml` of each stack gets four additions (below).

Rules for the whole procedure:

- The Kotlin and the Go image never run against the same database at the same
  time: both would run the jobs. `platform deploy` and `platform rollback`
  stop the old container before they start the new one; never start a second
  backend by hand next to the stack's own.
- A check of a copy of a database runs on a Docker network without a way out
  (`--internal`): the copy holds the technical My ITMO token, the ISU cookie
  and the Gemini key, and a job that used them would rotate the token of the
  real environment or call ITMO for real.
- Steps marked **owner** need the owner's hands or decision: they touch the
  server, GitHub or the apps.

## Before

All of these hold before the change is merged into `dev`.

1. **Replay clean.** The replay stand of wave 3 (`deploy/replay/`,
   `docs/go-rewrite/replay.md`) shows no difference between Kotlin and Go
   that `docs/go-rewrite/platform.md` does not list as intended.
2. **CI green on the pull request**: the `go` job and the `build` job (the
   Kotlin reference) of `ci.yml`.
3. **The image starts against a copy of the development database, and the
   Kotlin image starts on that copy afterwards** (the rollback rehearsal).
   Done on 2026-12-17 on a laptop, with a dump of development and the image
   development ran that day
   ([the result](../go-rewrite/image.md#checked-on-a-copy-of-the-development-database)).
   **Owner**: repeat it on the server, as below, if a migration, the
   migration runner or the stack file's flags changed since, or before
   production with a dump of production. It needs an image built from the
   branch, since `deliver.yml` publishes one only after the merge.
4. **The server's stack files are edited** as in
   [Server changes](#server-changes), for `itmowidgets-dev` before the merge.
   The edits are harmless for the running Kotlin image.
5. **`V44` is in place before the Go image arrives.** The
   [database rules](database.md#migrations) say a release that changes the
   framework carries no migration, so `V44` ships with a Kotlin image first
   and the cut-over itself changes no schema. Development has it since
   2026-12-17 (image `sha-70812dad78bb`: `Successfully applied 1 migration
   ... now at version v44`, 43 history rows), and production since the same
   day (release `v1.23.1` of that commit through `release.yml`, the same
   Flyway lines and 43 history rows). The Go image then logs no bootstrap
   line at its first start. Should an environment still be at `V43`, the Go image
   applies `V44` itself (the bootstrap below); that order was checked on a
   copy of the development database as well.
6. A latency baseline of development on the Kotlin image, for the comparison
   after the switch:

   ```sh
   BASE=https://dev.widgets.alllexey.dev IW_TOKEN=... sh docs/go-rewrite/probe.sh dev-kotlin 10
   ```

### The copy check and the rollback rehearsal

On the Mac, from the branch to merge: build the image for the server and copy
it over (no registry involved):

```sh
docker build --platform linux/amd64 -f deploy/go/Dockerfile -t iwb-go-check:candidate .
docker save iwb-go-check:candidate | gzip | ssh alllexey.dev 'gunzip | docker load'
```

On the server (`ssh alllexey.dev`), in a private scratch directory:

```sh
umask 077
work=$(mktemp -d /mnt/raid/backups/go-check.XXXXXX)
cd /mnt/raid/srv/web/itmowidgets-dev
# A fresh dump of development; platform deploy's own dumps in
# /mnt/raid/backups/deploys/itmowidgets-dev/ work as well.
docker compose --env-file .env -f compose.yaml exec -T database sh -ec \
  'exec pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" --format=custom' > "$work/dev.dump"
kotlin=$(sed -n 's/^BACKEND_IMAGE=//p' .env)   # the Kotlin image development runs now
cd "$work"
pw=$(openssl rand -hex 16)

docker network create --internal iwb-go-check
docker run -d --name iwb-go-check-db --network iwb-go-check \
  -e POSTGRES_DB=itmowidgets -e POSTGRES_USER=postgres -e POSTGRES_PASSWORD="$pw" \
  -e DB_USER=itmowidgets -e DB_PASSWORD="$pw" \
  -v /srv/platform/stacks/itmowidgets-dev/postgres/001-app-role.sh:/docker-entrypoint-initdb.d/001-app-role.sh:ro \
  postgres:17
sleep 10   # until `docker logs iwb-go-check-db` says "ready to accept connections" twice
docker exec -i iwb-go-check-db pg_restore -U postgres -d itmowidgets --no-owner --no-acl --role=itmowidgets --exit-on-error < dev.dump
docker exec iwb-go-check-db psql -U postgres -d itmowidgets -Atc \
  "SELECT count(*), max(installed_rank) FROM flyway_schema_history"
```

If `001-app-role.sh` is not at that path, use the one of this repository
(`deploy/postgres/001-app-role.sh`). Note the two numbers of the last line.

Start the Go image on the copy, with no keys and no seeds:

```sh
db="-e DB_URL=jdbc:postgresql://iwb-go-check-db:5432/itmowidgets -e DB_USER=itmowidgets -e DB_PASSWORD=$pw"
docker run -d --name iwb-go-check-app --network iwb-go-check $db -e NODE_NAME=go-check \
  --cap-drop ALL --security-opt no-new-privileges:true iwb-go-check:candidate
sleep 20; docker logs iwb-go-check-app 2>&1 | head -40
docker exec iwb-go-check-app wget -qO- http://127.0.0.1:8080/api/health; echo
docker exec iwb-go-check-app wget -qO- http://127.0.0.1:8080/api/app/version-info; echo
docker exec iwb-go-check-app wget -qSO /dev/null http://127.0.0.1:8080/api/friends 2>&1 | head -1
docker exec iwb-go-check-db psql -U postgres -d itmowidgets -Atc \
  "SELECT version, success FROM flyway_schema_history ORDER BY installed_rank DESC LIMIT 2"
```

Expected:

- one `module on` or `module off` line per module; `push: Firebase is not
  configured`; no `ERROR` line before `instance is active`;
- on a copy without `V44` (development runs `V43` today):
  `bootstrap: migrated a schema without the leader lease` with `applied: 1`,
  then `leader lease taken` and `instance is active` with
  `migrationsApplied: 0`; on a copy that already has `V44`, no bootstrap line
  and `instance is active`;
- `/api/health` `{"status":"active","node":"go-check"}`, `version-info` a
  JSON envelope, `/api/friends` `401`;
- `flyway_schema_history` has exactly one row more than before, `44` with
  `success` true;
- jobs that need the network log their failures at `WARN` or `ERROR`:
  expected, the network has no way out. On a copy with a stored My ITMO
  credential these are `Sport dictionaries failed`, `Sport catalog failed
  category=NETWORK` and `Sport limits failed`, each with `TRANSPORT_FAILED`.
  Any other `ERROR` is not expected.

Then the rollback rehearsal: stop Go, start the Kotlin image of development on
the migrated copy with the flags the edited stack file adds, and Go again:

```sh
docker stop -t 60 iwb-go-check-app && docker rm iwb-go-check-app
docker run -d --name iwb-go-check-kotlin --network iwb-go-check $db \
  -e JAVA_TOOL_OPTIONS='-Xms64m -Xmx512m -XX:+UseSerialGC' \
  --cap-drop ALL --security-opt no-new-privileges:true "$kotlin"
sleep 60; docker logs iwb-go-check-kotlin 2>&1 | grep -E 'Flyway|Successfully validated|Schema|Started|ERROR' | head -20
docker stop -t 60 iwb-go-check-kotlin && docker rm iwb-go-check-kotlin
docker run -d --name iwb-go-check-app --network iwb-go-check $db -e NODE_NAME=go-check \
  --cap-drop ALL --security-opt no-new-privileges:true iwb-go-check:candidate
sleep 20; docker logs iwb-go-check-app 2>&1 | grep -E 'instance is active|ERROR'
```

Expected: Kotlin logs `Successfully validated 44 migrations` (or 43 plus a
future version it ignores, if its image predates `V44`), `Schema ... is up to
date` and `Started`; its jobs fail for lack of network, nothing else. Go
then logs `instance is active` with `migrationsApplied: 0` and no
bootstrap line.

Clean up everything the check made, the dump included:

```sh
docker rm -f iwb-go-check-app iwb-go-check-db
docker network rm iwb-go-check
docker rmi iwb-go-check:candidate
rm -rf "$work"
```

## Server changes

**Owner.** The server's stack files are in `srvscripts`
(`stacks/itmowidgets-dev/compose.yaml`, `stacks/itmowidgets/compose.yaml`);
the copies the stacks run from are `compose.yaml` in
`/mnt/raid/srv/web/itmowidgets-dev` and `/mnt/raid/srv/web/itmowidgets`.
`deploy.conf` and the stack's `Dockerfile` stay as they are (see
[What stays on purpose](#what-stays-on-purpose)).

Order, per stack: first the `.env` line, then `compose.yaml` (it refuses to
run without `NODE_NAME`), then the deploy. Development before the merge into
`dev`; production before the `release.yml` run that ships Go. Editing the
files restarts nothing: the edits take effect when the next deploy recreates
`backend`, so a Kotlin deploy in between runs with them too.

### 1. `.env`

Development (`/mnt/raid/srv/web/itmowidgets-dev/.env`):

```sh
cd /mnt/raid/srv/web/itmowidgets-dev
grep -q '^NODE_NAME=' .env || printf '\nNODE_NAME=home-dev\n' >> .env
```

Production (`/mnt/raid/srv/web/itmowidgets/.env`): the same with
`NODE_NAME=home`.

`NODE_NAME` is the `X-Node` header of every response and the holder of the
leader lease (`home-dev/<process id>`); without it both carry the container id.
The Kotlin image ignores it.

### 2. `compose.yaml`

The same edit in both stacks. In the `backend` service:

Replace the comment above `backend:`

```yaml
  # Exactly one replica by design: schedulers take no distributed lock and the sport
  # notification alternation phase lives in process memory. Do not scale this service.
```

with

```yaml
  # The Go image (deploy/go/Dockerfile of itmo-widgets-backend). One replica: jobs run only in the
  # instance that holds the leader lease in the database, so a second replica would only be a warm
  # standby. `platform rollback` may still start a Kotlin image with this file: nothing below may
  # be Go-only until the Kotlin sources are deleted.
```

After `DB_PASSWORD: ${DB_PASSWORD:?Set the application database password}`
in `environment`, add

```yaml
      # The X-Node header and the holder of the leader lease; without it, the container id.
      NODE_NAME: ${NODE_NAME:?Set the node name of this deployment, for example home-dev}
```

Replace the memory comment above `JAVA_TOOL_OPTIONS` (keep both variables and
their values):

```yaml
      # Memory: without these the JVM sizes itself for the whole host (4 GB heap, G1, one malloc
      # arena per core) and sits at about 1 GB. The heap follows the live set (about 100 MB) up to
      # -Xmx; /tmp/gc.log in the container shows it after each collection.
```

with

```yaml
      # Kotlin image only, kept for `platform rollback` to it: the Go binary reads neither (it is
      # static and does not use the C allocator). Without them a rolled-back JVM sizes itself for
      # the whole host (4 GB heap, G1, one malloc arena per core) and sits at about 1 GB.
```

After the `volumes` list of `backend` (before `expose:`), add

```yaml
    cap_drop:
      - ALL
    security_opt:
      - "no-new-privileges:true"
    # SIGTERM starts the ordered shutdown of up to about 45 s (jobs, lease, request drain, the
    # last counter flush); Docker's default of 10 s would cut it.
    stop_grace_period: 60s
```

Then, per stack:

```sh
# on the Mac, in srvscripts: commit, then
git push server main             # updates /srv/platform on the server
# on the server
cd /mnt/raid/srv/web/itmowidgets-dev
cp -p compose.yaml "/mnt/raid/backups/archive/itmowidgets-dev-compose-$(date -u +%Y%m%d).yaml"
cp /srv/platform/stacks/itmowidgets-dev/compose.yaml compose.yaml
docker compose --env-file .env -f compose.yaml config --quiet && echo valid
```

(production: `itmowidgets` in place of `itmowidgets-dev`). Record the change in
`srvscripts/docs/architecture.md` as usual.

### What the edits do to a rollback

`platform rollback` (and the automatic rollback of a failed deploy) starts the
previous Kotlin image with the edited file:

- `NODE_NAME`: an unknown variable to Spring; ignored.
- `JAVA_TOOL_OPTIONS`, `MALLOC_ARENA_MAX`: kept, so the JVM keeps its memory
  limits. Removing them now would let a rolled-back Kotlin image grow to about
  1 GB; they go only when the Kotlin sources do.
- `cap_drop: [ALL]`, `no-new-privileges`: the JVM runs as uid 10001 on port
  8080 and needs no capability; the rehearsal above runs it with both.
- `stop_grace_period: 60s`: Kotlin stops in a few seconds; it only waits longer
  if it hangs.

### What stays on purpose

- `deploy.conf`: `SMOKE_URLS` stays `/api/app/version-info`. `/api/health`
  would be the better check for Go (200 only once the instance holds the lease
  and has migrated, while `version-info` answers as soon as the process
  listens), but the Kotlin image answers it 401, so a rollback to Kotlin would
  fail its own smoke test. Switch it when Kotlin is deleted; until then the
  owner checks `/api/health` after every deploy (below).
- No compose `healthcheck` and no `read_only: true`: the Kotlin image has no
  `backend` binary and writes to `/tmp`. The Go image brings its own
  `HEALTHCHECK` (`backend healthcheck`, `/api/ready`), so `docker ps` shows
  Go's health without one.
- `build:`, the stack's `Dockerfile` and `.dockerignore`: they build the Kotlin
  image from a jar and are used only by the manual fallback, never by
  `platform deploy` (`up --no-build`). They go when Kotlin is deleted; the Go
  manual fallback is in [deployment](deployment.md#manual-release-procedure).
- `group_add`, the analyzer socket mount and the Firebase key mount: the Go
  image runs as the same uid 10001 and reads `SHEET_ANALYZER_SOCKET` and
  `FIREBASE_KEY_PATH` like Kotlin, so they work unchanged.

Every variable the stacks pass is read by `internal/platform/config` with the
same name, default and meaning, `DB_URL` in its JDBC form included;
`JAVA_TOOL_OPTIONS` and `MALLOC_ARENA_MAX` are the only ones Go does not read.

## Development

1. **Owner**: [Before](#before) is done, the `itmowidgets-dev` edits are in
   place.
2. **Owner**: merge the pull request into `dev`. `deliver.yml` tests Go, pushes
   `sha-<12 hex>` of the merge commit, runs `platform deploy itmowidgets-dev`,
   and fast-forwards `master` once the deploy succeeded. Follow it with
   `gh run watch` on the `deliver` run.
3. The first minutes (`ssh alllexey.dev platform logs itmowidgets-dev`, or
   `docker logs -f itmowidgets-dev`):
   - `module on` for every module the `.env` enables and `module off` with a
     reason for the rest; compare with what development had on
     (`REVIEWS_SYNC_ENABLED`, `AI_SUMMARY_ENABLED`, `SHEET_RULES_ENABLED`).
     A module the `.env` turns on that says `module off`, or a `WARN` like
     `push: the Firebase key cannot be used`, is a configuration problem:
     fix forward or roll back.
   - `listening`, then, if the database is still at `V43`, `bootstrap:
     migrated a schema without the leader lease` with `applied: 1`; then
     `leader lease taken` with `node: home-dev` and `instance is active`.
   - no `ERROR` line; no `stopping: the schema does not match this binary`.
4. Checks from the Mac:

   ```sh
   curl -s https://dev.widgets.alllexey.dev/api/health; echo           # {"status":"active","node":"home-dev"}
   curl -s https://dev.widgets.alllexey.dev/api/ready; echo            # {"status":"ready",...}
   curl -si https://dev.widgets.alllexey.dev/api/app/version-info | grep -i -e '^HTTP' -e '^x-node'
   ssh alllexey.dev platform history itmowidgets-dev | tail -2         # ok, Kotlin tag -> sha tag
   ```

   `/api/health` answering 401 means Kotlin still runs.
5. The jobs run for real (they log only failures; a success is `DEBUG`):
   - the lease is renewed: `SELECT holder, fencing_token, expires_at FROM
     job_leader` (as in [database](database.md#inspecting-the-migration-history),
     through `exec -T database psql`) shows `home-dev/...` and an `expires_at`
     less than 30 s ahead, moving on every read;
   - the sport catalog refreshes every ten minutes: the sport runs of the web
     admin's system page (`GET /api/admin/system/sport`) get a new `SUCCESS`
     run within ten minutes;
   - daily counters are flushed every minute: `SELECT day, metric, sum(value)
     FROM stats_daily WHERE day = current_date GROUP BY 1, 2` grows;
   - no `job failed` line in the log after the first quarter of an hour.
   The daily jobs (00:20 statistics, 04:15 and 04:25 retention, 04:40 ISU
   maintenance, 05:00 reviews sync, 05:30 AI summaries, Moscow time) run the
   next night: look at the log of that morning for `job failed`.
6. **Owner**: the pass over the clients (half an hour, below).
7. Latency: run `probe.sh` with `BASE=https://dev.widgets.alllexey.dev` and
   the label `dev-go`, and compare with the `dev-kotlin` run of
   [Before](#before) and the home-server column of
   [the baseline](../go-rewrite/baseline.md#client-side-with-a-token). Go
   should not be slower on any route; `GET /api/friends` and
   `GET /api/sport/friends/sport-bookings` are the heavy ones. Development has
   little traffic, so `sh docs/go-rewrite/caddy-latency.sh 1 dev.widgets.alllexey.dev`
   says more about errors (the `5xx` column must stay empty) than about
   percentiles.
8. Let development run on Go for at least a few days, through every daily
   job, before production.

### The pass over the clients

On development builds of the apps (they talk to `dev.widgets.alllexey.dev`)
with your own account and, where a second person is needed, a test account.
Each line is a screen or flow and the routes behind it
([contracts](../contracts/)).

Android:

- Start the app: sign in or reopen; no error banner (`PUT /api/users/me/id-token`,
  `POST /api/device/register-device`, `GET /api/app/version-info`).
- Profile and privacy: change one privacy setting and back
  ([privacy](../contracts/privacy.md)).
- Friends: list, incoming and outgoing requests, a friend's profile and
  schedule; send a request to the test account, accept it there, and see the
  push arrive on both ([friendships](../contracts/friendships.md),
  [notifications](../contracts/notifications.md)).
- Schedule: open today; the upload runs in the background
  (`POST /api/schedule/lessons/sync`); friends on a lesson show
  ([schedule](../contracts/schedule.md)).
- Sport: my free and auto entries, join and leave a queue, sections and their
  slots, the friends' bookings, the monthly limit
  ([sport automation](../contracts/sport-automation.md)).
- A subject's links: list, add a link (it goes to premoderation), vote
  ([subject links](../contracts/subject-links.md)).
- A teacher: reviews, the summary dots, write or edit an own review
  ([teacher reviews](../contracts/teacher-reviews.md)).
- "Устройства": the list, pair the web (below), revoke it
  ([connections](../contracts/connections.md#devices)).
- Moderation notices, if the account has any.

iOS: start and sign in, friends with a push from the test account, a sport
queue join and leave, "Устройства".

Web (`https://dev.widgets.alllexey.dev/app/`): sign in by pairing with the
phone; then the admin ([admin](../contracts/admin.md)): dashboard, statistics
(one page of each group), users and roles, the moderation queue with one
decision and its undo, "Система" (sport runs, app versions, client versions,
service credentials without values), reviews (sync state, AI summaries),
the audit log with the decision just made. Sign out.

An agent or the MCP server, if one is paired with development: it keeps its
connection and receives an event (`GET /api/client/events`).

Anything that answers differently from Kotlin is a bug of the Go port: note the
route, the request and the answer, and decide between fixing forward and
rolling back (below).

## Rollback

```sh
ssh alllexey.dev platform rollback itmowidgets-dev     # or itmowidgets
```

It switches `BACKEND_IMAGE` back to the image that ran before the last deploy
(the Kotlin one right after the cut-over) and recreates `backend`, waiting for
the smoke URL as a deploy does. What it leaves:

- the schema as it is: `V44` stays applied, `job_leader` and the
  `lease_holder`/`lease_expires_at` columns stay; the Kotlin image validates
  the history the Go runner wrote and ignores them;
- the data Go wrote stays and is read by Kotlin as its own (same tables, same
  values); service credentials Go rotated are the current ones for Kotlin too;
- the work leases: Kotlin clears its `running_since` flags at start as always;
- `platform rollback` again returns to Go (the previous image is now the Go
  one); a later deploy of a new `dev` commit is Go again in any case.

Roll back when users or the owner's pass hit a failure without a quick fix
(sign-in, pushes, sport queues, data that looks wrong), when the process
crashes or restarts, on `stopping: the schema does not match this binary`, or
when a job does something in the world it should not (a push twice, a My ITMO
call storm). Fix forward when the failure is narrow and the fix is small: a
`dev` merge deploys it in minutes, and on development nobody but the owner
and the testers is affected. On production prefer the rollback first and the
fix on development afterwards.

After a rollback of development, the next merge into `dev` deploys Go again:
hold merges until the fix is in.

## Production

**Owner**, only after development has run Go long enough and the owner gives
the go-ahead.

1. The `itmowidgets` edits of [Server changes](#server-changes) are in place
   (`.env` with `NODE_NAME=home`, then `compose.yaml`).
2. `gh workflow run release.yml -f version=X.Y.Z` from `master`, approve the
   `production` environment. `release.yml` needs no change: it tags the image
   `deliver.yml` built and tested for that commit (now Go) and deploys it.
3. The same first-minutes checks as on development, with
   `https://widgets.alllexey.dev` and `node: home`. If a Kotlin release has
   applied `V44` already, there is no bootstrap line.
4. What is different there:
   - real users and real traffic: watch the log for `ERROR` and `job failed`
     over the first hour, and compare `sh docs/go-rewrite/caddy-latency.sh 1`
     the next day with [the baseline](../go-rewrite/baseline.md#server-side-real-traffic)
     (`5xx` stays empty; p50 and p95 per route not worse);
   - real pushes: sport notifications and friendship pushes go to real phones.
     Ask one tester to confirm a friendship push arrives; watch the push
     counters of the admin's server statistics
     ([server statistics](../contracts/server-statistics.md)) for failures;
   - the service credentials: production's My ITMO token, ISU cookie and
     Gemini key are used by Go for the first time. Their statuses in the web
     admin (`GET /api/admin/system/credentials`) must stay `OK` after the first sport refresh (ten minutes), the
     first ISU check and the first AI summary run;
   - the first run of each daily job on production data: the next morning,
     check the log of 00:20-05:30 Moscow for `job failed`, the admin reviews
     page for the 05:00 sync and the 05:30 summaries, and that the retention
     jobs deleted only what they should (`sport_update_logs` older than 90
     days, sport attempts older than 30);
   - the sport automation runs every minute at second 30 against real queues:
     within the first hour, a queue entry of a test account must get its
     attempt when a place frees up, exactly once.
5. Rollback is the same command with `itmowidgets`. A production rollback is
   followed by a rollback or a fix of development, so the next release does
   not ship the same image again.

## After

When production has run Go for a while without a rollback, a separate change
deletes the reference. Not part of the cut-over:

- the Kotlin sources and tests: `src/main/kotlin`, `src/test/kotlin`,
  `src/architectureTest`, `src/compatCore120Test`, `src/compatCore170Test`,
  `build.gradle.kts`, `settings.gradle.kts`, `gradle/`, `gradlew`,
  `gradlew.bat`, `gradle.properties`, `src/main/resources/application.properties`
  and the other Spring resources; the migrations, the golden fixtures and the
  AI prompts move to their Go-era places (the migrations need `migrations.go`
  and the root `.dockerignore` changed with them);
- the `build` job of `ci.yml` and its released-dependency guard; whether
  released Core still decodes the fixtures (`compatCore*Test`) needs another
  home or is dropped;
- the generation of `docs/openapi.json` from the Kotlin controllers
  (`OpenApiSnapshotTest`): Go then owns the document;
- `deploy/Dockerfile` and `deploy/.dockerignore` (the Kotlin image), and
  `deploy/go/` moves up into `deploy/` next to `compose.yaml`;
- on the server: `JAVA_TOOL_OPTIONS` and `MALLOC_ARENA_MAX`, the `build:`
  block, the stack's `Dockerfile` and `.dockerignore`; then `read_only: true`,
  a compose healthcheck and `SMOKE_URLS` with `/api/health` become possible;
- the statements in the docs that describe the Kotlin reference as still in
  the tree.
