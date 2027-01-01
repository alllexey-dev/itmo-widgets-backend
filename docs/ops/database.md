# Database

Backend runs on PostgreSQL 17. Its migration runner (`internal/platform/migrate`)
creates and evolves the schema with the scripts of
`migrations/`, the only source of DDL, which the binary
embeds (the Go package in that directory). The runner is Flyway-compatible: it
keeps Flyway's `flyway_schema_history` table, rows and checksums, so a Kotlin
image (Flyway 12, releases up to `v1.23.1`) and the Go image validate each
other's history.

## Schema contract

- Applied migrations are immutable. A change is a new `V<n>__*.sql`; a mistake
  is corrected by a later migration. Never repair a checksum in place; the
  runner has no baseline or clean, and refuses a baseline row.
- Which migration created a table is the file in
  `migrations/` (each starts with a comment saying what it
  adds) and the feature document that owns the table; the rules for adding one
  are in [Migrations](#migrations).
- The role initializer (`deploy/postgres/001-app-role.sh`) creates only the
  non-superuser application role, which owns `public` so the backend can
  migrate.
  It runs only on an empty data directory; later credential changes are a
  coordinated rotation, not an `.env` edit.
- Migrations must pass against real PostgreSQL; H2 is not a compatibility check.
- Keep the container mount target `/var/lib/postgresql/data`; a major PostgreSQL
  upgrade is a separately verified procedure.

## Migrations

Rules for every new `V<n>__*.sql`:

- The runner validates the history before it migrates and has no
  out-of-order mode, so a lower version that reaches a database after a higher
  one fails validation and stops the process. Applied versions newer than the
  binary's scripts are ignored, so an older image starts on a newer schema.
  Only the active instance migrates, when it takes the leader lease
  ([multi-node](../go-rewrite/multi-node.md#migrations)). Migrations merge and
  reach `dev` and production in ascending order.
- Take the next free number after the highest `V<n>` on `dev`. If another
  branch takes it first, rename yours before merging.
- A migration is never edited once it has reached `dev`: the checksums
  include comments too.
- Expand only: no rename or drop of a column or table the previous release image
  still reads, so a rollback to that image stays image-only (no image reads
  a column it does not know; Hibernate `validate` of a Kotlin image
  ignores extra columns). Right after the cut-over the previous image is a
  Kotlin one ([cut-over](go-cutover.md#rollback)). A drop
  waits for the release after the one that stopped reading it. The one exception so far is
  `V26__drop_alpha_clients.sql`, which drops the alpha's agent, pairing and web
  session tables in the same release as their replacement (no users had them):
  an image before V25 no longer starts against that schema, so its rollback is
  a database restore from the backup taken before the deploy.
- A table is renamed with a view of the old name left behind, as
  `V34__table_names.sql` does: the previous image reads, writes and locks rows
  through the view, so the rollback stays image-only. The views are dropped by
  the release after the one that stopped using the old names. The second
  exception: `V35__drop_old_table_names.sql` drops the views of V34 in the same
  release (the owner's call, to keep the schema free of them), so an image
  before V34 no longer starts against that schema and its rollback is a
  database restore from the backup taken before the deploy.
- A release that changes the framework carries no migration, so it rolls back
  without a schema question.
- Every migration bumps the "Covers the schema of V1–V<n>" line of
  [`account-deletion.sql`](account-deletion.sql); one that references `users`
  also updates the script and its test (`internal/app/account_deletion_test.go`).
- A migration's effect is tested against real PostgreSQL in the tests of the
  feature that owns the table; every test database is migrated by the runner
  with every script (`internal/testkit/pgtest`). The runner's own tests
  (`internal/platform/migrate`) pin the checksums of the scripts and the
  newest version: a new script updates `TestEmbeddedScriptsReproduceTheGoldenChecksums`.

## Tables

A table name starts with the feature that owns the table and says what a row
is. Names since `V34__table_names.sql`:

| Area | Tables | What a row is |
|---|---|---|
| Users | `users`, `user_settings`, `user_roles`, `study_groups`, `user_study_groups`, `faculties`, `qualifications` | an account, its privacy settings and roles, the study groups of its ID token |
| Friends | `friendships` | a request or a friendship |
| Schedule | `schedule_lessons`, `schedule_flows` | a lesson of the schedule a user uploaded; a schedule flow seen in it |
| Sport catalog | `sport_lessons`, `sport_sections`, `sport_teachers`, `sport_time_slots`, `sport_buildings`, `sport_update_logs`, `sport_update_logs_new_lessons` | the shared My ITMO catalog and the log of its refreshes |
| Sport bookings and queues | `sport_bookings`, `sport_auto_sign_entries`, `sport_free_sign_entries`, `sport_slot_subscriptions`, `sport_slot_occurrences`, `sport_attempts`, `sport_attempt_reports` | a booking My ITMO confirmed, a queue entry, a section (a repeating slot) and its dates, a reserved notification attempt and what a device reported about it |
| Subject links | `subject_links`, `subject_link_revisions`, `subject_link_votes`, `subject_link_pins` | a link, its premoderated revisions, votes and the pinned one |
| Teacher reviews | `teacher_reviews`, `teacher_review_revisions`, `teacher_review_votes`, `teacher_review_flows` | an own review, its revisions and votes, the flows sent with it |
| Reviews project and AI | `external_teacher_reviews`, `external_teacher_review_votes`, `external_review_sync_state`, `teacher_summaries`, `teacher_summary_state` | a copied review and its votes, the sync state, an AI summary and the state of its job |
| ISU cache | `isu_flows`, `isu_flow_members`, `isu_flow_teachers` | a schedule flow as ISU lists it (`potok_id` is the flow id) |
| Moderation | `moderation_cases`, `moderation_decisions`, `moderation_decision_reverts`, `moderation_reports`, `moderation_notices`, `moderation_settings`, `user_restrictions` | a case, a decision and its undo, a report, a notice to the author, a policy value, a restriction |
| Agent sign-in | `connection_session_deliveries` | one sealed offer or the receipt and session awaiting closure per participating connection |
| Push and clients | `push_devices`, `client_installs`, `connections`, `connection_users`, `connection_events`, `connection_pair_challenges`, `connection_clients`, `connection_client_grants`, `connection_client_keys`, `connection_client_assertions` | a push registration, an install the `X-Client` header reports, a connected client, its user's event log (and the inert agent beta grant), a pairing, a registered client app, a grant it may request, a confidential client's public key and an assertion id it used |
| Web services | `services`, `service_access`, `sso_sessions` | a web service of the site, a person's role in it, the hash of a browser's `iw_sso` cookie |
| Sheet rules | `sheet_rules`, `sheet_rule_state` | the AI rule of a Google sheet, the state of the analysis job |
| Private sheet connections | `sheet_sync` | one owner's generation, revision and settings while an agent is connected |
| Statistics | `stats_daily`, `stats_people_daily`, `stats_clients_daily`, `stats_user_active_weeks` | a daily counter, the nightly active people and builds, an account's active week |
| Service | `app_settings`, `service_credentials`, `admin_audit`, `job_leader` | a setting, a service credential, an admin action, the one leader lease of background work |

`V44__job_leader.sql` is for the Go Backend
([multi-node](../go-rewrite/multi-node.md)): the `job_leader` row (`holder`,
`fencing_token`, `expires_at`; seeded empty and expired) and the nullable
`lease_holder` and `lease_expires_at` of `external_review_sync_state`,
`teacher_summary_state` and `sheet_rule_state`. The Kotlin image neither reads
nor writes them: its run leases stay `running_since`. They hold instance
names, no user data.

`V45__link_sheet_match.sql` adds nullable `full_name` and `name_key` to
`isu_flow_members` and a nullable aggregate `sheet_match` to
`subject_link_revisions`. No backfill: member names appear on the next
[ISU refresh](isu-verification.md#flow-link-readers); old revisions keep
no match. The previous binary can run on V45.

`V46__sheet_connections.sql` adds [automatic sheet sync](../contracts/sheet-connections.md).
Only the first phone read with a claimed agent creates a `sheet_sync` row:
`generation`, whole-snapshot `revision` and a JSONB `settings` object keyed
by `<subjectId>:<periodKey>`. The ordinary `sheet_sync_agents` view selects
qualifying connection rows, without storing a second copy.

Two triggers keep erasure atomic even on image rollback. A departure locks
only that owner's snapshot before checking for another agent. The registry
trigger runs at commit, after any bulk revocations, and clears snapshots
if the seeded client no longer qualifies. Neither trigger runs on a poll.
The foreign key also cascades on account deletion. Use the V46
[deletion script](account-deletion.sql) even after image rollback.

`V48__web_services.sql` adds the [web services](../contracts/services.md):
`services`, `service_access` (by ISU number, without a foreign key, so a role can
be granted before the account exists) and `sso_sessions`, which goes with its
connection. All three start empty; services are registered in the web admin. The
previous binary can run on V48. Use the V48 [deletion script](account-deletion.sql)
even after image rollback: the previous image does not delete `service_access` rows.

`V49__client_sessions.sql` adds `connection_client_sessions`, the hashes of the
ITMO.ID sessions minted for clients
([rule](../contracts/connections.md#the-client_session-rule)), and fills it from
the live rows. The previous binary can run on V49: it leaves no new hashes, so
sessions minted during a rollback follow the old rule.

`V50__sport_terms.sql` adds `sport_terms`, the sport semesters My ITMO named as
current. The previous binary can run on V50: it neither reads nor writes them.

Only tables were renamed in V34: columns, constraints, indexes and sequences
keep their names, so `fk_user_active_weeks_user` belongs to
`stats_user_active_weeks`. V34 left each old name (`lessons`,
`user_subject_flows`, `isu_potoks`, `isu_potok_members`, `isu_potok_teachers`,
`groups`, `user_groups`, `user_sport_lessons`, `sport_section_subscriptions`,
`sport_section_occurrences`, `devices`, `client_instances`, `client_users`,
`client_events`, `pair_challenges`, `stat_daily`, `people_daily`,
`client_daily`, `user_active_weeks`) as a view of its table, and
`V35__drop_old_table_names.sql` drops those views: since V35 an old name does
not exist. A migration test that checks an old name migrates to an explicit
target at or before V34.

## Files

| File | Purpose |
|---|---|
| `migrations/V<n>__*.sql` | the schema, one immutable file per version; see [Migrations](#migrations) |
| `deploy/compose.yaml` | server stack: `backend` (the Go image), `database` and `gemini-proxy`; only `backend` joins the external `web` network and the internal `gemini` network of the proxy |
| `deploy/gemini-proxy/config.example.json` | the shape of the `gemini-proxy` config with placeholders; the real `config.json` is ignored by git |
| `deploy/compose.local.yaml` | isolated local PostgreSQL on loopback port 55432 |
| `deploy/go/Dockerfile` | the image: the static Go binary on Alpine, UID/GID 10001, built from the repository root ([image](../go-rewrite/image.md)) |
| `deploy/go/compose.yaml`, `deploy/go/.env.example` | Backend with its own PostgreSQL on one host, every variable with its default |
| `deploy/postgres/001-app-role.sh` | application role initializer |
| `deploy/.env.example` | non-secret template; copy to an ignored `.env` |

Never print `.env`, resolved Compose configuration or container environment;
validate with `docker compose config --quiet`.

## Tests

Store, migration, startup and concurrency tests run a disposable PostgreSQL 17
through testcontainers-go with synthetic data; they need Docker, not `.env`,
credentials or a network. The startup tests (`internal/app`) run the real
binary's wiring with fakes of My ITMO, ISU, Gemini, Firebase and the other
outside systems and verify start, restart, the leader lease, shutdown,
preserved tokens and settings, upstream failure and retry, and fatal schema
drift. The runner's tests (`internal/platform/migrate`) migrate an empty
database like Flyway, check that the Go runner writes the rows Flyway writes
and accepts a history Flyway wrote, and refuse a changed checksum, a failed
row and a baseline. The credentials store tests check that a seed is written
only into a row without a value. The Kotlin migration suites, one class per
script, went with the Kotlin code (tag `v1.23.1`,
`src/test/.../platform/migration/`).

How to run them is in [development](../development.md#build-and-tests).

One `go test` process starts one container (`internal/testkit/pgtest`),
migrates a template database once and gives every test its own copy. The
container stops and removes itself ten seconds after its test process is gone,
however it ended, so nothing is left behind with Ryuk off.

## Inspecting the migration history

Locally (see [development](../development.md)) or on the server, without
reading user tables:

```bash
docker compose --env-file deploy/.env -p itmowidgets-local -f deploy/compose.local.yaml exec -T database sh -ec \
  'psql -X -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "SELECT version, description, success FROM flyway_schema_history ORDER BY installed_rank"'
```

## Service credentials

The credentials store (`internal/feature/credentials`) keeps the technical My
ITMO tokens, the ISU cookie and the Gemini API key in `service_credentials`,
each call in its own short transaction; a rotated bundle is committed before
the OAuth callback returns. `MY_ITMO_REFRESH_TOKEN`, `ISU_KEYCLOAK_IDENTITY`
and `GEMINI_API_KEY` are seeds only:
Backend writes one only into a row without a value and never replaces a stored
one, so a stale seed in `.env` is harmless but should be removed after the
first successful use. Missing or invalid credentials degrade sport refresh
(catalog retries every ten minutes, reference data hourly) and the ISU check
without stopping HTTP. An invalid configuration and a migration history that
does not match the scripts stop the process; an unreachable database does
not: `/api/ready` answers 503 and the instance retries. Statuses,
rotation and replacement by an admin are in
[service credentials](service-credentials.md).

## Refresh outcomes and retention

The sport catalog refresh (`internal/feature/sport/catalog`) writes catalog rows and their `sport_update_logs` row in
one short transaction; HTTP, queue transitions and FCM stay outside it. A row
holds a timestamp, `SUCCESS`/`PARTIAL`/`FAILED`, elapsed milliseconds, received,
new, updated and skipped counts and an optional category (`AUTH`, `NETWORK`,
`HTTP`, `MAPPING`, `PERSISTENCE`, `INTERNAL`); never an exception message, body
or token. Missing lessons are never deleted because a response omits them.

Daily cleanup at 04:15 Europe/Moscow removes logs older than the retention
cutoff in batches, and at 04:25 the sport attempts reserved before theirs with
their reports ([attempt reports](../contracts/sport-automation.md#attempt-reports)):

| Environment variable | Default |
|---|---|
| `SPORT_UPDATE_LOG_RETENTION_DAYS` | 90 |
| `SPORT_ATTEMPT_RETENTION_DAYS` | 30 |
| `TECHNICAL_LOG_RETENTION_BATCH_SIZE` | 1000 |

The tracked Compose file does not forward these optional variables; add them
through a reviewed override. Cleanup never touches lessons, queues, bookings,
users, settings or quota history.

## Connections and events

`V47__session_delivery.sql` adds nullable pairing markers and one
[deferred session slot](../contracts/session-delivery.md) per participating
agent. No backfill or new grant. J8 discards expired ciphertext and unused
session ids past expiry. The previous image can run on the expanded schema
while delivery is disabled. Never enable delivery with old readers: they
do not recognize reserved sessions. On V47 use the V47
[deletion script](account-deletion.sql) even after image rollback.

`connections` keeps only the SHA-256 of each connection token and, for an agent
or MCP server, the `sid` and end of its own ITMO.ID session.
`connection_pair_challenges` keeps the SHA-256 of the claim secret, the 32-byte key
commitment and, between approval and its single claim, the HPKE ciphertext; the
claim deletes the ciphertext, and a job every minute expires codes, deletes
ciphertext left a minute past expiry and rows older than a day.
`connection_events` is the per-user log agents long-poll; `connection_users` keeps
`last_event_seq` and the inert grant of the closed agent beta (no check reads it;
kept for an image-only rollback, dropped in a later release), monotonic after rows go. An hourly job
(minute 25, Europe/Moscow) deletes expired events and all but each user's newest
1000, revokes approvals nobody claimed within 15 minutes and web connections
unused for 30 days, forgets the `sid` of revoked connections once the session
expired or the phone ended it, and deletes revoked connections 90 days later
once they hold no `sid`. Rules and settings are in
[connected clients](../contracts/connections.md).

## Daily counters

`stats_daily` holds per-day counts of what Backend sees happen: a Moscow day, a
metric, two labels from code and a number, no user, IP, token or path. Counts
are kept in memory and added to their rows once a minute and on shutdown, so a
crash loses at most the last minute. Rows are kept indefinitely and account
deletion does not touch them. What is counted:
[server statistics](../contracts/server-statistics.md).

## Admin data

`app_settings` holds runtime values an admin edits: the app versions
(`app.latest`, `app.minimum`, `app.note` and the `app.ios.*` ones), whose
missing keys fall back to the environment, and the monthly auto-sign limit
`sport.auto_sign_limit`, 10 while missing
([sport automation](../contracts/sport-automation.md)). `admin_audit` is
insert-only: role changes, moderation policy changes, sport settings changes,
app version changes, manual reviews sync starts and credential
replacements with the acting admin, never payloads or tokens. Backend reads and
writes secrets only in `service_credentials`; `admin_audit` records
replacements without values.
