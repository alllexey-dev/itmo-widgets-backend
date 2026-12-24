# Backend documentation

## Contracts

- [Wire compatibility](contracts/compatibility.md) — what may and may not change
  while installed clients decode responses, the supported client versions, kept
  wire details and status codes. Every contract below follows it.
- [Teacher reviews](contracts/teacher-reviews.md) — own premoderated reviews and
  Reviews project copies in a teacher's profile, votes, reports, verification,
  the AI summary and the summary levels for tone dots.
- [Subject links and moderation](contracts/subject-links.md) — visibility by schedule
  flow, revisions, premoderation, votes, reports and moderator actions.
- [Privacy and capabilities](contracts/privacy.md)
- [Friendships and public profiles](contracts/friendships.md)
- [Notifications](contracts/notifications.md) — FCM envelope, event payloads
  and device registration.
- [Sport automation](contracts/sport-automation.md) — routes, queues, forecasts,
  delivery.
- [Schedule](contracts/schedule.md) — the uploaded schedule snapshot, reads of
  another user's schedule and friends on a lesson.
- [Year recap](contracts/recap.md) - what ITMO.Widgets knows of a student's
  2026 and the admin switch of who sees it. Temporary.
- [App version metadata](contracts/app-version.md) - latest and minimum
  versions per platform, and the `X-App-Version` header apps send.
- [Client statistics](contracts/clients.md) - the `X-Client` header every
  client sends, what is recorded per user and how long.
- [Server statistics](contracts/server-statistics.md) - daily counters of
  pairing steps, pushes, My ITMO calls, friendship changes and HTTP answers:
  what is counted, the labels, what is never stored, retention.
- [Deferred session delivery](contracts/session-delivery.md) - disabled agent pilot and recovery after a lost response.
- [Connected clients](contracts/connections.md) - agents, MCP servers and the
  web as connections: enrollment, scopes, pairing, connection tokens and the
  `iw_client` cookie, the `client_session` rule, «Устройства», revoke, the
  agent event long-poll and who books a sport place.
- [Web services of the site](contracts/services.md) - the registry of services,
  one role per person and service, what the reverse proxy asks, the headers a
  service gets, the menu and the `iw_sso` cookie's use.
- [Private sheet connections](contracts/sheet-connections.md) - automatic sync with a connected agent, edit order and erasure.
- [Sheet rules](contracts/sheet-rules.md) - the AI rule of a Google Sheet a
  link shares with a flow or everybody: eligibility, the two routes, statuses,
  reason codes and the rule shape.
- [Admin API](contracts/admin.md) — web admin routes, role matrix and response shapes.

Backend owns the wire types (`internal/wire`, see
[Architecture](architecture.md)); the golden fixtures in
[`contract/`](../contract/README.md) pin their JSON and the golden tests
reproduce them.

[`openapi.json`](openapi.json) is the OpenAPI 3.1 catalog of every route,
tagged by feature. It is a checked-in file, edited by hand with the route or
wire type it describes; the route-set test fails when the registered routes
differ from it
([wire compatibility](contracts/compatibility.md#openapi-document)).

## Operations

- [Moderation](ops/moderation.md) — the web admin, role assignment (`ADMIN` by
  SQL), link and review revision decisions, restrictions and policies.
- [Database](ops/database.md) — schema contract, migration rules, tests,
  refresh outcomes and retention.
- [Reviews sync](ops/reviews-sync.md) — the daily copy of teacher reviews from
  the Reviews project, its settings, lease, full reload and logs.
- [Service credentials](ops/service-credentials.md) — `service_credentials`
  (My ITMO tokens, the ISU cookie, the Gemini key), seeds, rotation, replacement
  by an admin.
- [ISU verification](ops/isu-verification.md) — the ISU session, the check
  whether a teacher taught a review's author, its queue, cache and logs.
- [AI summaries](ops/ai-summaries.md) — summaries of teacher reviews: the
  replaceable provider (Codex on the host, Gemini), input, prompt and answer check, runs and budget, configuration, the
  `gemini-proxy` sidecar, the key and logs.
- [Sheet rules](ops/sheet-rules.md) - the host `sheet-analyzer` protocol,
  storage, runs, budget and staleness, configuration, the socket mount and logs.
- [Sheet analyzer](../sheet-analyzer/README.md) - the host service behind sheet
  rules: downloads a public Google Sheet, pseudonymises it, asks the Codex
  CLI for a score rule, validates and sanitises it; its unix-socket
  protocol, statuses, configuration, `systemd --user` unit and install steps.
- [Account deletion](ops/account-deletion.md) — deleting an account on request
  with [`account-deletion.sql`](ops/account-deletion.sql): confirmation by web
  sign-in, backup, the placeholder author of published links and reviews,
  verification and the answer to the user.
- [Deployment](ops/deployment.md) — the delivery pipeline, environments, where
  to look up what runs where, backups, rollback, the web container and the
  `/app/` route.
- [Go cut-over](ops/go-cutover.md) - the record of the switch of development and
  production from the Kotlin image to the Go one (v1.24.0): checks before, the server's
  stack edits, what to watch, the pass over the clients, rollback, and what
  goes once no Kotlin image is a rollback target.

## Decisions

- [Decisions](decisions/README.md) - Backend decisions that were argued once:
  migrations, privacy audiences, friendships, people search, the push guard,
  subject link moderation, review verification, AI summaries, sheet rules,
  the client platform and the Go rewrite.

## Code

- [Development](development.md) — local setup, running Backend, build and
  tests, where the Kotlin implementation went.
- [Architecture](architecture.md) — modules and platform packages, the package
  rules and their test, where a route, wire type, SQL, job, migration and test
  go.
- [Go rewrite](go-rewrite/README.md) - the record of the port from Kotlin:
  decisions, wire and job behavior, the intended differences, multi-node, the
  image, baseline latencies.

## Rules

How changes are made and released is in
[`CONTRIBUTING.md`](../CONTRIBUTING.md); history in
[`CHANGELOG.md`](../CHANGELOG.md).
