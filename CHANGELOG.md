# Changelog

## Unreleased

Migrations V48, V49 and V50 are additive. The 1.26.0 server can run on the new schema.

Sport:

- `GET /api/sport/auto-sign/forecast` lists the lessons expected after the
  published ones, up to the end of the sport term. Auto-sign refuses a date that
  will have no lesson, and also takes lessons for passing the standards and of the
  external study ([contract](docs/contracts/sport-automation.md#forecast)).
- The sport queues are a [closed module](docs/development.md#sport-queues). A
  build without it has no queue routes; everything else works. The public image
  `itmo-widgets-backend` is built without it. Migration V50.

Fixes from the server's logs:

- A schedule upload with a repeated `pairId` is stored without the repeats instead
  of being refused whole ([contract](docs/contracts/schedule.md#snapshot-upload)).
- An id token that does not verify is 400, not 500.
- `sheet-analyzer`: a workbook over the million characters Codex takes goes with
  fewer students, the same ones on every tab, and the answer is still checked
  against the whole workbook. Such sheets used to fail every time as `cli_error`.
  Russian labels like «Максимум» in a roster column are no longer taken for
  people. Update the host service.

Security:

- A path with a percent-encoded letter or slash is a 404. Such a spelling went
  around the recent approval of admin and moderation routes and around the list
  of phone-only routes: the rules read the path as sent, the router decoded it.
- A web connection's token counts only in its cookie, any other only in the
  header. In the header a web token skipped the same approval and the CSRF check.
- An ITMO.ID session minted for a client stays a client's after a disconnect, a
  renewal or the deletion of the account
  ([rule](docs/contracts/connections.md#the-client_session-rule)). Its last access
  token used to pass for the phone's. Migration V49.
- `itmo:sso` can no longer be requested as required by any client.
- One person's app and browsers share 600 requests per minute; lookups and
  profiles have [hourly limits](docs/contracts/friendships.md#limits).
- The first pairing requests after a start could take every database connection
  and wait for one more. The client registry is now read before the transaction.
- `sheet-analyzer` recognises names in capitals, with the initials first, double
  and foreign ones, hides every other text of a roster column, and redacts
  handles and local phone numbers. Fingerprints of such sheets change, so they
  are analysed once more. Update the host service.

- [`GET /api/app/stats`](docs/contracts/server-statistics.md#public-total) answers anyone with
  the number of accounts, for the first screen of the site. It is counted at
  most once in 10 minutes. Contract change: `openapi`, `appStats`.
- [Web services of the site](docs/contracts/services.md): a registry of services
  under paths of `widgets.alllexey.dev`, one role per person and service, granted
  and revoked by an admin and audited. The reverse proxy asks `GET /internal/authz`
  who the visitor is; a closed service is a 404 to everyone without a role.
  `GET /api/nav` lists what the caller may open, `GET /internal/services/{id}/access`
  gives a service its people. A closed service may own a client app: pairing it
  needs the role, and revoking the role revokes the connection (ITMO.Widgets#889).
  Contract change: `openapi`, `siteNav`, `siteNavAnonymous`, `issueClientSso`,
  `adminServices_*`, `AdminAuditAction` `SERVICE_*`.
- [Year recap](docs/contracts/recap.md): `GET /api/recap/2026` answers what
  ITMO.Widgets knows of the caller's 2026 (their number, students of the faculty,
  places the sport queues got, lessons in common with friends) and two totals. An
  admin chooses who sees it, `PUT /api/admin/system/recap`: nobody (the default),
  admins or everyone. Temporary module `recap`. Contract change: `openapi`,
  `recap2026`, `recap2026Hidden`, `adminSystem_recapSettings`,
  `adminSystem_updateRecapSettings`, `AdminAuditAction` `RECAP_MODE_CHANGED`.
- Browsers get a second cookie, [`iw_sso`](docs/contracts/connections.md#the-sso-cookie),
  with a new connection or from `POST /api/client/sso`; signing out clears both.
- [Sheet matching](docs/contracts/subject-links.md#everyone): the estimate for ALL counts only students outside
  the author's own flows. A sheet of one large lecture flow no longer looks like one of the whole subject.
- A roster asked for while an ISU run was ending waited up to five minutes for the next one, and the sheet
  match said `NO_AUDIENCE`. Now such a request starts one more run at once.
- New optional variable `SITE_ORIGIN` (default `https://widgets.alllexey.dev`): the
  development stand needs its own origin there.

## 1.26.0 - 2026-12-22

No migrations. Admin access and moderation need the web of the same day; the
app is not affected. The AI summaries keep Gemini until `AI_SUMMARY_PROVIDER`
is set.

- Sheet matching estimates "everyone" from the students of the subject in
  every uploaded schedule instead of the author's own flows, and gives no
  estimate when it knows fewer than five students outside them
  ([contract](docs/contracts/subject-links.md#everyone)). Workbooks up to 100
  tabs, 32 MiB and 2,000,000 cells within 15 seconds (were 16, 4 MiB, 250,000
  and 5); 60 checks an hour (were 12).
- A moderation case of a link lists the other published links of the subject,
  repeats of the same address first. Contract change: `openapi`,
  `adminModeration_case`, `adminModeration_decide`, `adminModeration_revert`,
  `decide`, `moderationCases`.
- A resolved moderation case takes `HIDE` as well as `RESTORE`, so a moderator
  can take down a published link or review that has no open case. Published
  links next to a reviewed one name their case (`caseId`). Statistics keep the
  first closing of such a case. Contract change: `openapi`,
  `adminModeration_case`.
- AI summaries have a replaceable [provider](docs/ops/ai-summaries.md#providers):
  `AI_SUMMARY_PROVIDER=host` asks Codex through the host's `sheet-analyzer`
  instead of Gemini, which refuses the server's egress by country. New settings
  `AI_SUMMARY_MODEL` and `AI_SUMMARY_SOCKET`; the default stays `gemini` with
  `GEMINI_MODEL`. The input hash no longer names the model, so a switch keeps
  the ready summaries. Needs `sheet-analyzer` with the operation `complete`.
- `sheet-analyzer`: the operation `complete` answers a prompt, a model CLI is a
  replaceable module, and a CLI failure says why (`cli_limit`, `cli_auth`,
  `cli_context`).
- The web asks to confirm admin access on the phone every 30 days instead of 7
  (`WEB_ADMIN_MAX_AGE`).

## 1.25.0 - 2026-12-20

Migrations V45-V47 are additive. The 1.24.0 server can run on the new
schema. This release requires neither a new app version nor broader grants.

- Sport: check places three seconds after each pass, backing off to a minute
  on upstream errors. Serve both queues on each pass. Reserve up to the
  available places in FIFO order in the free queue. Stop on a booked report
  and [retry by outcome](docs/contracts/sport-automation.md#retry-intervals),
  with a five-minute floor for iOS alerts. A missing report keeps the normal
  15-minute interval without ending the entry early. New entries allow up to
  50 attempts. Existing ones keep their stored cap (ITMO.Widgets#792).
- An agent can [report a refused sport attempt](docs/contracts/sport-automation.md#agent-refusals)
  by its event ID. Only a committed cancellation of that entry notifies
  the owner. Plain cancellations and older agents do not trigger this alert.
  Contract change: `openapi`, `reportAgentSportRejection`, `SportRejectedAttemptRequest`,
  `SPORT_AGENT_REJECTED_PAYLOAD`.
- Subject links: `POST /api/links/match` previews a public spreadsheet
  against the author's verified flows. It loads up to five tabs in parallel
  and recognizes the personnel number column in ISU exports.
  A preview can compare an entered URL with "Only me" selected. It does
  not publish the link or store its result. Saving a private link starts no
  check. Shared saves no longer wait for Google: `links.match` runs after
  commit and recovers pending checks on restart. Moderators see the counts on
  shared revisions; a poor or unknown fit is left for manual review.
  V45 adds the aggregate and the names of members to the expiring ISU
  cache ([contract](docs/contracts/subject-links.md#sheet-matching)).
- Private [sheet connection sync](docs/contracts/sheet-connections.md)
  follows the owner's connected self-hosted ITMO.Widgets agents. Existing
  and new choices require a row confirmed by the owner's ISU. Edits use
  the snapshot's `ETag`; the last disconnect or account deletion erases
  it. V46 adds `sheet_sync` and cleanup triggers, independent of AI rules
  (ITMO.Widgets#791). Contract change: `openapi`, `PutSheetConnectionRequest`,
  `sheetConnections`, `putSheetConnection`, `deleteSheetConnection`.
- New accounts share the day and month of birth with accepted friends by
  default, on every client version. Existing accounts keep their choice,
  including no choice (hidden). No schema change or backfill (ITMO.Widgets#736).
- Friend requests and acceptances still notify the recipient's devices
  but no longer add [agent events](docs/contracts/connections.md#events).
  `friends:read` keeps list access and existing events expire normally.
- [Agent signals](docs/contracts/connections.md#check-signals):
  `POST /api/client/signals` accepts source names only and requests a
  [background check](docs/contracts/notifications.md#background-checks)
  on the owner's Android and iOS devices. Optional protocol-2 watch scopes
  require a watch-aware phone and live grants. The Devices screen keeps
  inactive choices visible so editing another permission does not remove them.
  No registry grants are seeded. Existing connections gain no rights.
  `GET /api/client/sheets` gives every agent authorised for grades the same
  current cell selectors. No separate sheet permission, settings events,
  confirmations or per-agent copies.
  Contract change: `openapi`, `CHECK_REQUEST_PAYLOAD`, `ClientSignalsRequest`,
  `clientSignals`, `openPairingWatch`, `clientSheets`.
- Recheck a parked agent poll from the last page it actually read, so an
  event committed on another instance cannot be delayed until the poll deadline.
- V47 adds [session delivery](docs/contracts/session-delivery.md) for an
  explicitly registered agent (ITMO.Widgets#789). The pilot switch
  `AGENT_DELIVERY_ENABLED` defaults to false. No new grants. Contract change:
  `openapi`, `registerDelivery`, `agentDelivery`, `decideDelivery`, `ownerDelivery`,
  `publishDelivery`, `cancelDelivery`, `closeDeliverySession`, `DeliveryOffer`,
  `RegisterDeliveryRequest`, `DeliveryDecisionRequest`, `CancelDeliveryRequest`
  and `DeliveryClosedRequest`.

## Earlier changes through 1.24.0

- Backend runs as the Go program (`cmd/backend`, `internal/`) instead of the
  Kotlin/Spring Boot application ([decision 0046](docs/decisions/0046-go-rewrite.md)).
  Clients: nothing changes; the routes, JSON, status and error codes, FCM
  payloads and the schema are the same, and every response now also carries
  `X-Node`. New anonymous probes `GET /api/health` (200 on the active
  instance) and `GET /api/ready` (200 while the process and its database
  answer). Operators: `deliver.yml` runs `gofmt`, `go vet` and `go test` and
  builds `deploy/go/Dockerfile` (the image name and tags stay, so
  `platform deploy`, `history` and `rollback` work as before, back to a Kotlin
  image included); `deploy/compose.yaml` takes the required `NODE_NAME`, a
  60 s `stop_grace_period` and drops all capabilities; jobs run only on the
  instance that holds the `job_leader` lease, and the start log is JSON with
  one line per module. The server's stack files need the same edits before
  the deploy, as listed in the [cut-over runbook](docs/ops/go-cutover.md),
  which also has the checks and the rollback.
- The Kotlin sources, the Gradle build, its CI job and the Kotlin image's
  `deploy/Dockerfile` are removed: the Kotlin implementation is the tag
  `v1.23.1`, its last release. The migrations moved to `migrations/` and the
  golden fixtures to `contract/`, contents unchanged; consumers that read
  `src/test/resources/contract` or the version line of `build.gradle.kts`
  from a Backend commit need the new paths. `docs/openapi.json` and the
  fixtures are no longer generated or recorded: they are checked-in files the
  tests pin (route set, JSON of the wire types), edited by hand. The suites in
  which released Core 1.2.0 and 1.7.0 decoded the fixtures went with Kotlin.
- `V44__job_leader.sql` adds the `job_leader` row and the nullable
  `lease_holder` and `lease_expires_at` columns of the three job state tables
  for the Go rewrite ([database](docs/ops/database.md#tables)). Expand-only:
  no behavior change for the Kotlin image, which ignores them.
- A moderator may approve a pending or approved `ALL` subject-link revision for
  one of its stored `flowOptions`: `ModerationDecisionRequest.flowId`, until
  now only valid for a `FLOW` revision, narrows an `ALL` one to that flow, so
  the revision becomes `FLOW` with that `flowId` and the link row follows while
  it holds that revision's content. Undo returns both to `ALL`. A `flowId`
  outside the options, or for a revision without options, stays 400
  `invalid_request_data`. No migration: the decision snapshot's
  `prior_flow_id` (null for `ALL`) already tells the audience to restore. The
  wire is unchanged ([subject links](docs/contracts/subject-links.md#moderation)).
- Birthdays, with `V43__user_birthday.sql`: `PUT /api/users/me/id-token` stores
  the day and month of the id token's `birthdate` as `users.birthday` (`MM-DD`;
  the year is never stored). `UserData` has the new optional `birthday`, set
  for the owner and for accepted friends of an owner who chose to share it,
  `null` otherwise. `UserPrivacySettings` has the new optional
  `birthdayVisibility` (`FRIENDS`, `NOBODY`, `null` until the owner chooses,
  which hides it): absent or `null` on `PUT /api/users/me/privacy` keeps the
  stored value, so released apps change nothing, and `ALL` is 400
  `invalid_request_data`. No account shares a birthday before its owner chose
  to ([privacy](docs/contracts/privacy.md#birthday)), and a friendship push or
  agent event carries the person without it, so the FCM payload does not
  change. Operators: the store
  declarations and the privacy policy name the date of birth before this
  reaches production. In the OpenAPI document the body of the PUT is now
  `UserPrivacyUpdate`; the JSON released apps send is unchanged. Contract
  change: `openapi`, `myPrivacySettings`, `updateMyPrivacySettings`, the new
  `updateMyPrivacySettingsBirthday` and `UserPrivacySettingsBirthday`,
  `myUserData`, and every fixture with a `UserData`.
- Sport attempt reports name the FCM priority, with
  `V42__sport_attempt_priority.sql`: `SportAttemptReportRequest` takes the
  optional `priority` (what the message arrived with) and `originalPriority`
  (what it was sent with), each `HIGH`, `NORMAL` or `UNKNOWN`, null or absent on
  iOS and in older apps; an unknown name is 400 `invalid_request`. Both are
  stored on the report; the new daily counter `sport_attempt_priority` (sent,
  arrived) shows downgraded pushes as `HIGH` / `NORMAL`
  ([sport automation](docs/contracts/sport-automation.md#attempt-reports)).
  Contract change: `openapi`, `reportSportAttemptAndroid`,
  `SportAttemptReportRequestAndroid`.
- Sport attempt reports, with `V41__sport_attempts.sql`: every reserved sport
  attempt is a `sport_attempts` row written in the reservation's transaction
  (queue, entry, attempt number, owner, lesson, reserved at, executor `PUSH` or
  `AGENT`). Sport queue pushes carry the attempt's key
  `sport-<auto|free>:<entryId>:<attempt>` in the new top-level FCM data key
  `attempt` next to `recipient_isu`, on Android and iOS; released apps ignore
  it. The new `POST /api/sport/attempts/report` (the app's ITMO.ID bearer only)
  takes `SportAttemptReportRequest {attempt, lessonId, outcome, reason?,
  receivedAt, startedAt?, finishedAt}`, one report per attempt and install
  (`X-Client` `install`), stored as sent; unknown and foreign attempts are 404.
  Diagnostics only: a report never changes queue state. The executor of an
  attempt is now decided once at the reservation, and delivery follows it. New
  daily counters `sport_attempt`, `sport_attempt_report` and
  `sport_attempt_reported`. Attempts and reports are deleted 30 days after the
  reservation (`SPORT_ATTEMPT_RETENTION_DAYS`) and with the account
  ([sport automation](docs/contracts/sport-automation.md#attempt-reports)).
  Contract change: `openapi`, `reportSportAttempt`,
  `SportAttemptReportRequest`, `SPORT_AUTO_SIGN_LESSONS_PAYLOAD`,
  `SPORT_FREE_SIGN_LESSONS_PAYLOAD`.
- Self-hosted agents are open to every enrolled user: pairing and every agent
  request check only `itmowidgets.connections.agent-enabled`, no longer the
  per-user grant of the closed beta. The scopes, the per-entry connection cap,
  the rate limits, restrictions and the services opt-in stay. The grant is now
  inert: `PUT /api/admin/users/{isu}/agent-access` and
  `AdminUserDetail.agentAccess` are deprecated but still store and report it,
  and `connection_users.agent_access_granted_at` stays, so a rollback is
  image-only and restores the beta. A later release removes the route, the
  field and the column; `AGENT_ACCESS_GRANTED` and `AGENT_ACCESS_REVOKED` stay
  for written audit rows ([connections](docs/contracts/connections.md#clients)).
  Contract change: openapi (`adminUsers_setAgentAccess` and
  `AdminUserDetail.agentAccess` marked deprecated; the wire is unchanged).

- Web admin: every user of `GET /api/admin/friends/graph` carries `group`
  (`GroupData|null`), the user's current group by the rule of the audience
  statistics (the highest course, then the group name), for colouring the
  graph by faculty and course; null without a stored group. The route takes
  three queries instead of two, still whatever the number of users
  ([admin](docs/contracts/admin.md#friends-graph)). Additive. Contract change:
  `adminFriends_graph`.
- Web admin: `GET /api/admin/friends/graph` (admin only) answers every user
  and every friendship in one call, `AdminFriendsGraph {users, friendships,
  requests}`: accepted pairs and pending requests as links between ISU numbers
  ([admin](docs/contracts/admin.md#friends-graph)). Contract change:
  `adminFriends_graph`.
- Connected clients, step 2 of ITMO.Widgets ADR 0040
  ([decision 0040](docs/decisions/0040-client-platform.md)), with
  `V40__confidential_clients_and_identity.sql`. A `confidential` registry entry
  holds Ed25519 public keys (`ConnectionClientAdmin.keys`) and signs every
  create, renewal and claim with `clientAssertion`, a one-minute EdDSA JWS used
  once; a missing or failing one is 401 `invalid_client`, and the phone sees
  the entry as `ClientAppInfo.verified`. The new `identity` grant hands the
  client a JWT Backend signs (`PairingClaimResponse.identity`: ISU, name,
  connection id, five minutes), checked against the new anonymous
  `GET /api/pair/jwks`; without `CONNECTIONS_IDENTITY_KEY` identity is
  unavailable (409 `identity_unavailable` when asked for) and nothing else
  changes. A connection may hold `identity` and no scope
  (`ConnectionInfo.identity`, `scopes` all ungranted; changing its scopes is
  400). An entry's `returnUrl` reaches the phone in `ClientAppInfo.returnUrl`.
  The registry takes `itmo:refresh:<oidcClient>` for any ITMO OIDC client and
  `identity`, and needs a `widgets:*` grant or `identity`. A request without
  `Accept-Language` now reads Backend's texts in Russian whatever the server's
  locale (`spring.web.locale=ru`); `identity` also has English texts
  ([connections](docs/contracts/connections.md#confidential-clients)).
  Contract change: `claimPairChallenge`, `claimPairChallengeIdentity`,
  `openPairingConfidential`, `openPairingProtocol2`, `pairJwks`, `userDevices`,
  `updateConnectionScopes`, `clientMe`, `adminConnectionClients_list`,
  `adminConnectionClients_update`.
- The author of a subject link or a teacher review is told the outcome of a
  moderation decision on it: approval of a pending submission (by a moderator
  or the ISU check), rejection with the moderator's note, hiding and restoring.
  The decision writes a `moderation_notices` row (`V38__moderation_notices.sql`);
  once the 10-minute undo window has passed a minute job pushes it as
  `MODERATION_NOTICE_PAYLOAD` (iOS alert keys `notification_moderation_*`), and
  `GET /api/users/me/moderation-notices` lists the last 30 days for the app's
  bell. An undone decision is never told
  ([notifications](docs/contracts/notifications.md#moderation-notices)).
- A moderator can approve a flow link for another flow of its author. The
  link save takes an optional `flowOptions` (the `audiences` the client
  offered), Backend checks that each is one of the author's flows and stores
  them with the revision (`flow_options`, `V37__link_flow_options.sql`); the
  moderation case shows them as `SubjectLinkRevision.flowOptions`, and an
  `APPROVE` with `flowId` shows the revision, and the link while it holds that
  content, to that flow instead. The decision records the flow
  (`ModerationDecision.flowId`) and its undo moves the link back
  ([subject links](docs/contracts/subject-links.md#flow-options)).
- Links: a Google Drive file link (`drive.google.com/file/d/<id>`, `/open?id=<id>`)
  normalizes to the Google sheet of its id, so an `.xlsx` uploaded to Drive gets
  a sheet rule (`Посчитать с ИИ`) and joins the duplicates of that sheet.
  `V36__drive_file_links.sql` moves the links stored before (one on production).
- Connections: the pairing contract no longer has a code (SAS) for both
  screens to compare; the app, the web, the agent and itmo-mcp drop it. Docs
  only: no route, field or check of Backend changes.
- Connected clients become a platform (step 1 of ITMO.Widgets ADR 0040,
  [decision 0040](docs/decisions/0040-client-platform.md)): a registry of client
  apps in `connection_clients` and `connection_client_grants`
  (`V39__connection_clients.sql`, seeded with `itmo-widgets-agent`, `itmo-mcp`
  and `web`) replaces the hard-coded scopes of each client type, and the owner
  edits it through `GET /api/admin/connection-clients` and
  `PUT /api/admin/connection-clients/{id}` (audited as
  `CONNECTION_CLIENT_CHANGED`; suspending an entry revokes its live
  connections). Pairing gains protocol 2: `clientId` and `grants`
  (`widgets:<scope>`, `itmo:refresh:student-personal-cabinet`, `itmo:sso`) on
  create, `grants` on renew, `?protocol=2` on open (a protocol-2 challenge is 409
  `update_required` without it, a new error code), `granted` on approve.
  `ConnectionInfo` gains `clientId`, `app` and `itmoGrants`; `client` may be
  `app`. `POST /api/users/me/connections/{id}/itmo-closed` (app only) records
  that the phone took a live client's ITMO access back. Protocol-1 requests
  and the protocol-1 preview stay as they were
  ([connected clients](docs/contracts/connections.md#protocol-2)).
- Pushes are sent again: every FCM send failed with `Not in GZIP format` (550
  of 550 in the push counters since 2026-11-16, most likely since Spring Boot
  4.1 in 1.8.0). Firebase's default transport runs on the Apache HttpClient 5
  that Spring Boot manages, which since 5.6 decompresses the gzip answer itself,
  and `google-http-client` then failed to gunzip it again. Firebase now uses
  the JDK transport (`NetHttpTransport`); `FirebaseTransportTest` covers both.
- ISU: a members page served without the report (neither the list nor
  `nodatafound`) is asked once more before the request fails; it happened in 4
  of 59 requests a week on production, and the same flows read fine later. A
  `MAPPING` failure now names its reason in the log and `last_error`
  (`MAPPING members/93724 no-report`, `bad-isu`, `too-many-pages`, ...;
  [ISU verification](docs/ops/isu-verification.md#logs-and-errors)).
- Tables are renamed after the feature that owns them
  ([database](docs/ops/database.md#tables)); `V34__table_names.sql` renames 19
  tables and nothing else: `lessons` and `user_subject_flows` to
  `schedule_lessons` and `schedule_flows`, `isu_potok*` to `isu_flow*`,
  `groups` and `user_groups` to `study_groups` and `user_study_groups`,
  `user_sport_lessons` to `sport_bookings`, `sport_section_subscriptions` and
  `sport_section_occurrences` to `sport_slot_subscriptions` and
  `sport_slot_occurrences`, `devices` to `push_devices`, `client_instances` to
  `client_installs`, `client_users`, `client_events` and `pair_challenges` to
  `connection_users`, `connection_events` and `connection_pair_challenges`,
  and `stat_daily`, `people_daily`, `client_daily` and `user_active_weeks` to
  `stats_daily`, `stats_people_daily`, `stats_clients_daily` and
  `stats_user_active_weeks`. V34 leaves each old name as a view of its table
  and `V35__drop_old_table_names.sql` drops those views in the same release,
  so the schema keeps only the new names; a rollback to an image before V34 is
  a database restore from the backup taken before the deploy. No wire change.
  `docs/ops/account-deletion.sql` uses the new names.
- Backend talks to My ITMO through MyItmoApi 2.5.1 (`dev.alllexey:my-itmo-api`,
  was `my-itmo-api-kmp` 2.0.0). No wire change.
- Auto-sign and sections take only a timetable lesson, My ITMO lesson type 2,
  as a prototype ([sport automation](docs/contracts/sport-automation.md#live-catalog)):
  `POST /api/sport/auto-sign/entry/create` and `POST /api/sport/sections/create`
  answer a business-rule error for any other type, and
  `GET /api/sport/sections/slots` leaves such lessons out. Lessons of the other
  types (the extra ones of a term's first weeks, one-off ones) do not repeat two
  weeks later, so an entry made from one waited for a lesson that never came.
- Statistics of the admin web ([admin](docs/contracts/admin.md#statistics)):
  one route per tab, admin only, over a period of Europe/Moscow days
  (`?from=&to=`, 30 days by default, at most 1100), counts only.
  - `GET /api/admin/stats/sport` (`AdminSportStats`): sport entries by day,
    outcome, wait time, section and slot, and section subscriptions.
  - `GET /api/admin/stats/moderation` (`AdminModerationStats`): new reviews,
    votes, moderation cases with the daily backlog, decisions (a reverted one
    left out) and reports.
  - `GET /api/admin/stats/features` (`AdminFeatureStats`): use of each feature,
    people of the social features, friend requests and connections by day,
    privacy settings, and the pairing funnel per client.
  - `GET /api/admin/stats/audience` (`AdminAudienceStats`): account growth,
    active people now and per night, two retention views of the weekly
    registration cohorts, and accounts and active ones per faculty and course.
  - `GET /api/admin/stats/server` (`AdminServerStats`): answers, server errors
    and response times by day and by route group, My ITMO calls and failures
    by operation, and pushes by type and outcome.
  - `GET /api/admin/system/sheet-rules` (`AdminSheetRules`): the sheet rules by
    status, their failures and the day's analysis budget.
  - The placeholder that keeps a deleted account's published content is not an
    account in any of them (nor a user of a feature row or of `socialUsers`),
    nor in `GET /api/admin/dashboard` any more: its `users`, `newUsers7d` and
    `days[].newUsers` no longer count placeholders.
  - New collection behind them. Daily counters
    ([server statistics](docs/contracts/server-statistics.md)): `CONNECT`
    pairing steps, pushes per device, My ITMO calls, friendship changes and
    every `/api/` answer by route group, status class and latency bucket, kept
    in memory and added to `stat_daily` once a minute and on shutdown, with no
    user, IP, token or path. People ([client statistics](docs/contracts/clients.md#people)):
    `UserLastSeen` is the one definition of a user's last activity (the admin
    user's `lastSeen` comes from it too), every authenticated request records
    its Moscow calendar week per account, and a nightly job at 00:20 Moscow
    writes the day's active people.
  - `V31__stat_daily.sql`: `stat_daily`. `V32__activity_history.sql`:
    `people_daily` (counts only) and `user_active_weeks` (personal data, kept
    until the account is deleted; the account-deletion script deletes it).
- `InstallInfo.signedOutAt` in `GET /api/users/me/devices`
  ([connected clients](docs/contracts/connections.md#devices)): when
  `POST /api/users/me/installs/{instanceId}/sign-out` last signed the install
  out of pushes, null once it registers a push token again.
  `V30__install_push_signed_out.sql` adds the nullable
  `client_instances.push_signed_out_at`.
- New route `GET /api/schedule/friends?date=` (`List<FriendDay>`,
  [schedule](docs/contracts/schedule.md#reads)): every accepted friend whose
  schedule audience admits the caller and who has a lesson on a Europe/Moscow
  day (today by default), in friend order, with the day's lessons; three
  queries whatever the number of friends. For the app's bearer and the web,
  not for agents or MCP servers. `GET /api/schedule/lessons/{pairId}/friends`
  now takes the same fixed number of queries.
- A moderation decision can be undone for 10 minutes
  ([admin](docs/contracts/admin.md#undo-a-decision)): new route
  `POST /api/admin/moderation/cases/{id}/decisions/{decisionId}/revert` for the
  deciding moderator or an admin; the latest `APPROVE`, `REJECT`, `HIDE`,
  `RESTORE` or `DISMISS` of a case returns its target, the dismissed reports and
  the case exactly to what they were. Additive wire:
  `ModerationDecision.revertedAt` and `revertibleUntil` (also on
  `/api/moderation/**`), `AdminCaseItem.withdrawnByCaseId`; the queue `outcome`
  skips reverted decisions. Setting `itmowidgets.moderation.revert-window`
  (default `10m`). `V33__moderation_decision_reverts.sql` (expand-only): the
  `prior_*` snapshot of `moderation_decisions`, `moderation_decision_reverts`,
  `moderation_reports.dismissed_decision_id`,
  `moderation_cases.withdrawn_by_decision`; decisions taken before it cannot be
  undone. Account deletion moves reverts to the placeholder and sets
  `updated_at` on the links and reviews it keeps.

- Admin lists gain filters and names the web cabinet asked for
  ([admin](docs/contracts/admin.md)), all additive:
  - `GET /api/admin/moderation/restrictions?q=` searches an ISU prefix or a
    part of the name; `AdminRestriction.revokedByName`.
  - `AdminCaseItem.outcome` (`AdminCaseOutcome`, the latest resolving decision
    of a resolved case), `AdminReviewSummary.revisionStatus` and
    `AdminReviewSummary.teacherName`. Teacher names on list pages come from the
    memory cache, with at most 10 My ITMO lookups per page; the AI summaries
    list uses the same bound.
  - `GET /api/admin/audit` filters `actorIsu`, `action`, `targetType`,
    `target`, `from`, `to` (Moscow days); `AdminAuditEntry.targetName` names
    users and teachers.
  - `GET /api/admin/users` filters `role` and `restricted`;
    `AdminUserItem.activeRestrictions`.

- The monthly auto-sign limit is one global setting instead of a per-user value
  ([sport automation](docs/contracts/sport-automation.md)): `app_settings` key
  `sport.auto_sign_limit`, default 10 (was 3 per user), `0..100`, edited by
  admins and audited as `SPORT_SETTINGS_CHANGED`.
  `GET /api/sport/auto-sign/limits` keeps its shape.
  - New routes `GET` and `PUT /api/admin/system/sport/settings`
    (`AdminSportSettings`, [admin](docs/contracts/admin.md#system)).
  - `user_settings.auto_sign_limit` is retired and no longer read; it stays for
    an image-only rollback. `V29__auto_sign_limit_default.sql` sets its SQL
    default to 10; existing rows keep their values.

- AI rules for open Google Sheets ([ADR 0038](docs/decisions/0038-sheet-rules.md),
  [sheet rules](docs/contracts/sheet-rules.md)): for a link the caller sees
  whose approved content shares a Google sheet with a flow or everybody,
  Backend asks the host's `sheet-analyzer` over a unix socket for a rule the
  device applies, and caches it per sheet with a structure fingerprint. Off by
  default (`SHEET_RULES_ENABLED`, [runbook](docs/ops/sheet-rules.md)).
  - New routes `GET` and `POST /api/links/{id}/sheet-rule` (`SheetRuleResponse`).
  - `V28__sheet_rules.sql`: `sheet_rules` and `sheet_rule_state`.
- Reviews of sport coaches are trusted by the sport catalog
  ([ADR 0037](docs/decisions/0037-sport-teacher-reviews.md)): a review of a
  teacher with lessons in `sport_lessons` is verified at once on save, without
  ISU or My ITMO, and goes into the AI summary; the ISU queue skips coaches.
  `knownTeacher` counts the sport catalog. A coach's summary carries no exam,
  lab or homework tags (its input hash changes once, so existing coach summaries
  are rebuilt).
  - New route `GET /api/teachers/{isu}/reviews/hints` (`TeacherReviewHints`):
    `coach` and subject suggestions from stored academic pairs, with
    `Физическая культура` first for a coach
    ([teacher reviews](docs/contracts/teacher-reviews.md#editor-hints)).
  - `ModeratedTeacherReview.verifiedBasis` (`ISU_FLOW`, `SPORT_TEACHER`).
  - `V27__review_verification_basis.sql`: `teacher_reviews.verified_basis`, the
    new verification checks, and existing reviews of coaches become verified.
- Docs: the Reviews sync is on in production too, not only on development.
- The first read of a `FLOW` link whose flow has no ISU member list waits up to
  five seconds for the fetch instead of answering empty, so a classmate sees the
  link on the first open ([subject links](docs/contracts/subject-links.md#audiences-and-flow-membership)).
- Fix: when several such first reads of one flow arrived together, one of them
  could answer empty at once although the ISU fetch succeeded a moment later.
  They now make one request and wait for the same fetch (`FlowReaders`).
- Connected clients replace the alpha agents, pairing and web sessions
  ([connections](docs/contracts/connections.md), ITMO.Widgets
  `vibe/plans/connected-clients-plan.md`). No compatibility with the alpha: it
  had no users.
  - An agent, an MCP server or the web is a connection with its own `iwc_` token
    (SHA-256 stored), scopes per client type and, for an agent or MCP, its own
    ITMO.ID session signed in on the phone; Backend keeps only its `sid` and end.
    The web gets the token as the `iw_client` cookie (`X-Web-Request` CSRF);
    admin and moderation take a web connection approved within 7 days, else 401
    `reauth_required` and a `RENEW` approval on the phone.
  - New routes: `POST /api/pair/challenges`, `POST /api/pair/challenges/{id}/claim`,
    `POST /api/users/me/pair/{code}/open`, `POST /api/users/me/pair/{id}/approve`,
    `/api/client/{me,events,status,pair/renew,self}`, `GET /api/users/me/devices`,
    `PUT /api/users/me/connections/{id}/scopes`, `POST .../connections/{id}/revoke`,
    `POST .../connections/{id}/itmo-ended`, `POST /api/users/me/installs/{id}/sign-out`,
    `PUT /api/users/me/consent`.
  - Enrollment: an ITMO.ID bearer of a user who has not turned the services on
    gets 403 `not_enrolled` (consent and device registration enroll); the first
    bearer request no longer creates a user. Existing users are enrolled.
  - An ITMO.ID bearer of a connected client's own session gets 403
    `client_session`.
  - `PUT /api/users/me/id-token` stores the calling install's `sid`
    (`client_instances.itmo_sid`); `POST /api/device/register-device` stores the
    install id from `X-Client` (`devices.install_id`). `X-Client` gains
    `kind=mcp`; `alllexey-dev/itmo-mcp` is an official source.
  - Removed: `/api/agent/**`, `/api/web/**`, the alpha `/api/pair/challenges/{id}`
    poll, `/api/users/me/pair/{id}/reject`, `/api/users/me/connections`,
    `/api/users/me/web-login/**` (Core 1.7.0 declares the last two routes; 2.2
    apps get 404 there), `iw_session`, `iw_refresh`.
    `DEVICE_CONNECTED_PAYLOAD` is now `{connectionId, client, name, connectedAt}`.
  - Settings: `itmowidgets.connections.*` (`AGENT_ENABLED`, `MCP_ENABLED`,
    `WEB_CONNECTION_IDLE`, `WEB_ADMIN_MAX_AGE`) replace `itmowidgets.agent.*`
    and `itmowidgets.web-session.*`.
  - `V25__connections.sql` adds `connections`, `pair_challenges`,
    `client_users` (agent beta grants carried over), `client_events`,
    `users.enrolled_at`/`consent_version`, `client_instances.itmo_sid` and
    `devices.install_id`. `V26__drop_alpha_clients.sql` drops `web_sessions`,
    `web_login_challenges`, `agent_tokens`, `agent_events` and `agent_users`
    and the statistics rows of web sessions and agent tokens: not expand-only,
    a rollback below V25 needs the pre-deploy database backup.
- Security fixes from the 2026-10-20 audit:
  - Reading a `FLOW` subject link needs ISU: besides the viewer's uploaded
    schedule, ISU must list them among the flow's members (`FlowReaders`, the
    existing ISU member cache). A forged `lessons/sync` no longer reveals other
    flows' links. Unknown or day-old member lists are fetched in the background
    on read; until ISU answers such a link stays hidden. Owners always see their
    own links. Without an ISU session flow links stay hidden for others.
  - Only access tokens of the app's ITMO.ID client authenticate:
    `id.itmo.azp-mode=enforce` with `id.itmo.allowed-clients=student-personal-cabinet`
    (the dev client is gone from the list), and a token whose `typ` is not
    `Bearer` (an ID token) is 401. Production logs showed no other client.
  - Request bodies are capped at 2 MiB: a larger declared length is 413
    `invalid_request` before authentication, a chunked body past the cap is 400.
    `POST /api/schedule/lessons/sync` takes at most 2000 lessons and bounded
    texts, `POST /api/sport/sign/sync` at most 500 ids (400 `invalid_request_data`).
  No schema change.
- Client statistics (ITMO.Widgets ADR 0034): every request may carry
  `X-Client` (kind, version, build, channel, source, commit, base, os, browser,
  install). Backend records one row per app install, web session or agent
  token of the signed-in user in `client_instances` (deleted 180 days after the
  last request and with the account) and writes anonymous nightly totals to
  `client_daily`. Apps and agents without the header are recorded from
  `X-App-Version` and the agent's `User-Agent`. New admin route
  `GET /api/admin/system/clients` (official and custom builds apart, custom by
  upstream version); `AdminUserDetail` gains `clients`. `V24__client_instances.sql`
  adds both tables; the account-deletion runbook deletes the account's rows.
- Web sessions refresh themselves instead of ending: sign-in sets a one-hour
  access cookie `iw_session` and a rotating refresh cookie `iw_refresh`
  (`Path=/api/web/auth/refresh`); `POST /api/web/auth/refresh` rotates both in
  the same session, answers a just-rotated token without changes for 2 minutes
  and revokes the session when an older one is replayed. Sessions now end only
  after 30 idle days (was 14); the 60-day absolute limit and
  `WEB_SESSION_MAX_LIFETIME` are gone, and admin routes accept a sign-in up to
  7 days old (was 12 hours). New setting `WEB_SESSION_ACCESS_TTL`;
  `V22__web_session_refresh.sql` adds nullable columns to `web_sessions`, a
  rollback stays image-only, sessions signed in earlier keep their cookie.
- Every `UserProfile` carries the optional `requestedAt`: when the pending
  friend request between the viewer and that user was sent, set only for
  `OUTGOING` and `INCOMING` and `null` otherwise, so clients can show the time
  of incoming and outgoing requests. A request sent again after a cancel or
  reject has the new time. No schema change.
- Sport catalog: a lesson whose `date_end` comes from My ITMO on the wrong date
  (a weekly series ending two days before it starts) is no longer rejected.
  Its end is rebuilt on the start's Moscow date from `time_slot_end` and kept
  when 15 minutes to 6 hours long, the MyItmoApi 2.1.1 rule; each normalized
  lesson is logged once at INFO. Such lessons get auto-sign, sections, pushes
  and queues again.
- `PUT /api/users/me/id-token` also stores the token's `family_name` and
  `given_name`, and with both the account's name becomes «family_name
  given_name»: ITMO.ID's `name` claim lacks a part, so clients took wrong
  avatar initials from it. Every `UserData` carries the optional `familyName`
  and `givenName`. `V21__user_name_parts.sql` adds the nullable columns
  `users.family_name` and `users.given_name`; a rollback stays image-only.
- Admins moderate their own content: an admin decides cases about their own
  links and reviews (any action but restricting themselves), and switching
  premoderation off approves the acting admin's own submissions too. A
  moderator still waits for someone else.
- `PUT /api/users/me/id-token` also stores the token's `email` and `gender`
  (`male`/`female` as ITMO.ID sends them) on the caller's account. Every
  `UserData` carries the optional `gender` for declension in clients; email is
  in no response. `V20__user_email_gender.sql` adds the nullable columns
  `users.email` and `users.gender`; a rollback stays image-only.
- Agents revoke themselves: `DELETE /api/agent/self` (agent token only) runs
  the connections revoke for the calling token, so `agent unpair` ends a token
  that would otherwise keep polling. It works with agent access off; a second
  call is 401.
- Sport sections: a user subscribes to a slot (the same lesson every two weeks)
  from a booked lesson, and Backend queues every occurrence through an ordinary
  auto entry as soon as its forecast prototype is published, in subscription
  order and only while the monthly limit has a free slot. One occurrence can be
  skipped. `V18__sport_section_subscriptions.sql` adds
  `sport_section_subscriptions`, `sport_section_occurrences` and
  `sport_lessons.places_limit` (written by the limits pass). New routes under
  `/api/sport/sections`; the per-slot cap is a share of the lesson's places
  (`itmowidgets.sport.sections.cap-share`, `SPORT_SECTION_CAP_SHARE`, 0.5).
  A lesson's auto queue alternates section and manual entries 1:1, a section
  first (`SportAutoQueueOrder`, `itmowidgets.sport.sections.queue-order`,
  `SPORT_SECTION_QUEUE_ORDER`, `alternating` or `fifo`); attempts, the transfer
  and every queue position follow it. Section dates carry their position.

- Fix: iOS devices never appeared in the admin. An iOS build without push
  never registers a device, and its `X-App-Version` reports were dropped for
  lack of an iOS device. An `ios` report from a user with no iOS device now
  creates one without a push token (`V19__devices_without_push.sql`: nullable
  `fcm_token`, `push_provider` `NONE`, one such row per user and platform); a
  later registration with a token takes it over. Such devices get no pushes and
  do not count for sport attempts. A report also lands on a device that
  registered as `IOS` before it ever reported.
- Fix: every `GET /api/agent/events` answered 401, which agents treat as a
  revoked token: the answer is written in an async re-dispatch, which carried
  no authentication. Async and error re-dispatches of an already authorized
  request are now permitted.
- Fix: the hourly agent retention job ran outside a transaction and failed
  after purging events, so idle tokens were never revoked and long-revoked
  tokens never deleted.
- Profiles show the study groups stored from the user's ID token: responses no
  longer ask My ITMO for current groups (up to 3 s per uncached profile), so a
  friend's new group appears after they next open the app.
  `CurrentStudyGroupsService` and `MyItmoStudyGroupsSource` are gone;
  `GET /api/admin/users/{isu}` returns the stored groups in `user` too.
- Fix: `/api/web/auth/me` and `/api/users/me/data` failed with a lazy-loading error after open-in-view was turned off (1.10.0): users now load with their groups' faculties.
- Contracts for self-hosted agents (`docs/contracts/agent.md`) and device
  pairing with the connections list (`docs/contracts/pairing.md`).
- Self-hosted agents, beta: `V16__agent_tokens_and_events.sql` adds
  `agent_users`, `agent_tokens` and `agent_events`. New routes
  `GET /api/agent/me`, `GET /api/agent/events` (long-poll),
  `GET /api/agent/access`, `POST /api/agent/tokens` and the admin
  `PUT /api/admin/users/{isu}/agent-access`; `AdminUserDetail.agentAccess`.
  `iwa_` bearer tokens reach only their scopes' routes. A sport attempt goes to
  a user's agent live for `sport` instead of a push, and counts as reachable
  without a device; friendship events also go to an agent live for
  `friends:read`. An agent's `mark-satisfied` sends the new
  `SPORT_AGENT_BOOKED_PAYLOAD` push. Settings `itmowidgets.agent.*`
  (`AGENT_ENABLED`).
- Device pairing and connections: `V17__pairing.sql` extends
  `web_login_challenges` with the kind, key commitment, sealed bundle, scopes
  and opener, and the status `REJECTED`. New routes `POST /api/pair/challenges`,
  `GET /api/pair/challenges/{id}`, `POST /api/agent/pair/session`,
  `POST /api/users/me/pair/{code}/open`, `.../{challengeId}/approve`,
  `.../{challengeId}/reject`, `GET /api/users/me/connections` and
  `POST /api/users/me/connections/{id}/revoke`. An `AGENT` claim mints the
  agent token. Every claimed connection, the old web login included, sends the
  new `DEVICE_CONNECTED_PAYLOAD` push. The old web-login routes ignore keyed
  pairings.
- Backend starts without a Firebase key: with an empty `FIREBASE_KEY_PATH`
  push messages are logged instead of sent, for local development.
- CI builds pull requests; pushes to `dev` are built by the delivery workflow.
- `FIREBASE_KEY_PATH` may be left unset.
- Contributor docs: `CONTRIBUTING.md` and `docs/development.md`; the
  hand-written deployment log `docs/ops/deployments.md` is gone, its
  "where to look" table is in `docs/ops/deployment.md`.

### Fixes

- Deleted accounts: the placeholder that keeps published links and reviews no
  longer has `isu = -<ISU>`; it takes a negative ISU from the new sequence
  `deleted_user_isu_seq`, and its audit targets follow.
  `V14__deleted_user_placeholders.sql` renumbers the existing placeholders.
  `AccountDeletionService` and `docs/ops/account-deletion.sql` changed
  together; the runbook's report names the placeholder's ISU for the check.
  `GET /api/users/{isu}` answers for a placeholder (negative ISU) instead of
  400, and Backend no longer asks My ITMO about a non-positive ISU.
- `spring.jpa.open-in-view=false`: a request no longer holds a database
  connection while profiles are decorated with My ITMO groups. Users load with
  their groups, and `PUT /api/users/me/id-token` writes name and picture
  through the managed user.
- Moderation: a decision on a case about the moderator's own content is 403
  `permission_denied`, and so is `RESTRICT_USER` against a moderator or an
  admin unless the caller is an admin. Switching link premoderation off leaves
  the acting moderator's own submissions pending.
- Subject links: with premoderation on, a `FLOW` revision is `PENDING` with an
  open `SUBMISSION` case like an `ALL` one; flow membership comes from the
  uploaded schedule and proved nothing. The ISU check approves it without a
  moderator (`actor=POLICY`, a note with the flow size) when ISU lists the
  author in that flow and the flow has at most
  `itmowidgets.isu.flow-link-max-members` (default 50) members; otherwise, and
  while ISU is unavailable, it waits for moderators, and a moderator's decision
  is never overridden. `V15__flow_link_isu_check.sql` adds the queue columns
  `isu_check_due_at` and `isu_check_attempts` to `subject_link_revisions` and
  queues the FLOW revisions already pending. No wire change.
- `PUT /api/users/me/id-token` keeps the stored groups when the `groups` claim
  cannot be parsed instead of clearing them; the log line names only the error
  class. The `@Retryable` on `UserGroupUpdater` that could not retry inside
  the caller's transaction is gone.

## 1.9.1 — 2026-10-11

1.9.0 was never released: its GHCR image tag `v1.9.0` points to the image of
`13aba9a`; it has no git tag and was not deployed.

Additive for Android 2.1/2.2 and the 2.3 betas: no route or field is removed,
and the released Core 1.2.0 and 1.7.0 decode every fixture they know.
`V12__drop_my_itmo_storage.sql` (drops the unused `my_itmo_storage`) and
`V13__device_platform.sql` (expand-only, `fcm_token` kept); device platform
and push v2 with APNs alerts for iOS; account deletion
(`DELETE /api/users/me`); MyItmoApi 2.0.0. Rollback to 1.8.0 is image-only.

### Accounts

- `DELETE /api/users/me` deletes the caller's account through
  `AccountDeletionService` and returns `ApiResponse<String>`. It takes only a
  sign-in at most `itmowidgets.account.recent-auth` old (`ACCOUNT_RECENT_AUTH`,
  default `10m`): the bearer's ITMO.ID `auth_time` or the creation of the web
  session. Otherwise 403 with the new error code `recent_sign_in_required`;
  anonymous 401, a web session without `X-Web-Request: 1` 403 `csrf`. Fixture
  `deleteMyAccount`, `docs/openapi.json` (`user_deleteMyAccount`, error code).

### Database

- Migration `V12__drop_my_itmo_storage.sql` drops `my_itmo_storage`, the
  MyITMO token table that Backend has not read or written since V8
  (`service_credentials` holds the tokens). A rollback to 1.8.0 or 1.7.0 stays
  image-only; a rollback to 1.2.1 or older now needs the pre-deployment dump.

### My ITMO

- Backend talks to My ITMO through MyItmoApi 2.0.0 (`dev.alllexey:my-itmo-api-kmp`,
  Ktor with OkHttp) instead of 1.8.2; no route, fixture or schema changes.
  `MyItmoService` is the client's `TokenStorage` over `service_credentials`; a
  refresh token seeded from `MY_ITMO_REFRESH_TOKEN` or replaced by an admin is
  refreshed before the first My ITMO request. A failed refresh leaves the stored
  refresh token as it is.
- A sport lesson whose `date` or `date_end` is missing is skipped as before;
  other missing lesson fields now read as MyItmoApi's defaults (`0`, empty text),
  and a `null` row fails the whole answer as `MAPPING` instead of being skipped
  alone.

### Notifications

- `POST /api/device/register-device` takes the optional `platform`
  (`ANDROID`/`IOS`, default `ANDROID`), `alertsAllowed` (default `true`) and
  `appVersion`; every registration applies them, also to a known token, so an
  iOS device stored as `ANDROID` heals on its next registration. The token is
  trimmed. An iOS device with alerts off gets no pushes and reserves no sport
  attempt. Fixtures `RegisterDeviceRequestIos`, `registerDeviceIos`.
- Admin: `AdminDevice.platform` and `AdminDashboardTotals.devicesByPlatform`
  (fixtures `adminUsers_detail`, `adminDashboard_dashboard`).
- Migration `V13__device_platform.sql` adds `devices.platform`,
  `alerts_allowed`, `push_provider` and `created_at`, all with defaults and
  without a table rewrite; `fcm_token` keeps its name. A rollback to 1.8.0 or
  1.7.0 stays image-only.
- `IOS` devices get APNs alerts instead of data messages: `title-loc-key`,
  `loc-key` and `loc-args` from the app's frozen keys (new
  `notification_sport_place_free`), `mutable-content`, collapse id, thread id,
  interruption level and an expiration at the push's deadline, with the same
  `data` and `recipient_isu`. Android messages are unchanged.

## 1.8.0 — 2026-10-10

Additive for Android 2.1/2.2 and the 2.3 betas: no route or field is removed,
and the released Core 1.2.0 and 1.7.0 decode every fixture they know. Spring
Boot 4.1; `V11__device_app_version.sql` (expand-only, nullable columns);
client version reporting (`X-App-Version`) with admin stats; per-platform
version-info for iOS; web sessions 14 days idle / 60 days at most with a fresh
sign-in within 12 hours for admin and moderation routes; 401 for missing
credentials; Android FCM HIGH priority with a TTL. Rollback to 1.7.0 is
image-only.

### Web login

- Admin and moderation routes (`/api/admin/**`, `/api/moderation/**`) accept a
  web session only up to 12 hours after sign-in; an older one gets 401 with the
  new error code `reauth_required` (fixture `errors/reauth_required.json`) and
  stays valid on every other route. The limit is the setting
  `itmowidgets.web-session.admin-max-age` (`WEB_SESSION_ADMIN_MAX_AGE`), positive
  and at most the session's max lifetime. The ITMO.ID bearer path is unchanged.
  No migration.
- Web sessions (`iw_session`) now end after 14 days without requests or 60 days
  after sign-in instead of 2 and 12 hours; the cookie's `Max-Age` is 5184000.
  Both limits are settings, `itmowidgets.web-session.idle-timeout`
  (`WEB_SESSION_IDLE_TIMEOUT`) and `itmowidgets.web-session.max-lifetime`
  (`WEB_SESSION_MAX_LIFETIME`); ended sessions are deleted 90 days after expiry
  instead of 30. `web_sessions.last_seen_at` is written at most every 5 minutes.
  No migration.

### Authentication

- A protected route called without valid credentials (no bearer, an invalid or
  expired bearer, no or an expired web session) answers 401 with
  `ApiResponse{success: false, error: {code: "unauthorized"}}` and
  `WWW-Authenticate: Bearer` instead of 403 with an empty body. Privacy, role,
  `permission_denied`, `access_denied`, `restricted` and `csrf` denials stay 403.
  New golden fixture `unauthorized` (`errors/unauthorized.json`, kind `error`,
  `minCore` `1.8.0`).
- The JWT filter treats only token and key-set failures as an anonymous request;
  a database failure while resolving a verified caller is 500
  `internal_server_error`.
- A known caller is resolved with one read (user id joined with its settings
  row); registration and its insert-ignores run only on a miss.
- The ITMO.ID client (`azp`) of every access token is counted against
  `id.itmo.allowed-clients` (`student-personal-cabinet`,
  `student-personal-cabinet-dev`); `id.itmo.azp-mode=log` accepts all and logs
  `azp counts: {client: n}` once an hour. `enforce` rejects other clients with
  401 and stays off in v2.3.

### Code structure, build and tests

- Spring Boot 3.5.16 -> 4.1.1: Spring Framework 7, Spring Security 7,
  Hibernate 7.4, Jackson 3.1 (`tools.jackson`; annotations stay
  `com.fasterxml.jackson.annotation`), Flyway 12 through
  `spring-boot-starter-flyway`, Testcontainers 2, JUnit 6 and springdoc 3.1 for
  the OpenAPI snapshot. Kotlin stays 2.2.21. No migration and no wire change:
  every app, admin, web sign-in, request and FCM fixture is unchanged, and the
  released Core 1.2.0 and 1.7.0 decode every one they know.
- Request bodies are read as on Jackson 2: `null` for a JVM primitive still
  reads as its default and content after the JSON value is still ignored
  (`JacksonConfig`), so installed apps get no new 400s. The six enum guards
  still reject numbers, and the strict boolean and lookup deserializers keep
  their rules.
- FCM `data` is written by a copy of Spring's `JsonMapper` that omits `null`
  values and `null` map entries, as before.
- Rolling Spring Boot 4 back is image-only (`docs/ops/deployment.md`).
- No wire change: the app fixtures in `src/test/resources/contract/` are
  unchanged, and the released Core 1.2.0 and 1.7.0 decode every one they know.
- Spring Boot 3.5.6 → 3.5.16, the last open-source patch of 3.5 (Spring
  Framework 6.2.19, Hibernate 6.6.53, Jackson 2.21.4); `spring-retry` 2.0.13 is
  pinned in the version catalog, where Spring Boot 4 stops managing it. The test
  sources already compile against Spring Boot 4's nullness (`TestEntityManager`,
  `WebServer`, a mocked transaction manager), so the Spring Boot 4 step changes
  only the versions, Jackson 3, Testcontainers 2 and springdoc 3.
- The admin (`/api/admin/**`) and web sign-in (`/api/web/auth/**`) routes have
  response fixtures in `http/admin/` and `http/weblogin/`, named after their
  `docs/openapi.json` operationIds; no released Core reads them (`minCore`
  `1.8.0`). They pin the response shape Web reads.
- MyITMO calls go through `MyItmoGateway` in Backend types: the sport catalog,
  sign limits and the directory lookups no longer touch MyItmoApi models, and a
  MyITMO failure comes back as `MyItmoResult.Failure` instead of an exception.
- FCM `data` is written by a copy of Spring's `ObjectMapper` that omits `null`
  fields, instead of MyItmoApi's Gson; date-times now carry seconds
  (`12:00:00+03:00`), which every released app reads. The three FCM fixtures are
  unchanged.
- `ScheduleController` reads lessons and checks schedule privacy through
  `ScheduleService`; no controller imports persistence types any more, and the
  denial stays 403 `permission_denied`.
- Entities take their creation time from the caller's injected `Clock` instead
  of `now()` defaults.
- No wire change: every golden fixture in `src/test/resources/contract/` is
  unchanged, and the released Core 1.2.0 and 1.7.0 decode every one they know.
- Backend owns its wire DTOs and no longer depends on ITMO.Widgets Core;
  released Core appears only in the `compatCore120Test` and `compatCore170Test`
  suites, and the build uses no `-SNAPSHOT` or `mavenLocal()`.
- Sources are split into `feature/<feature>/{web,service,persistence,model}` and
  `platform/{security,error,config,http}` (`docs/architecture.md`); the
  `architectureTest` suite checks the package rules with Konsist.
- ktlint runs in `check`; every dependency version lives in
  `gradle/libs.versions.toml`; the Gradle build cache is on, and tests that read
  files outside their classpath declare them as task inputs.
- Tests: the migration suite is one class per script in
  `platform/migration/`, and no test pins the number of migrations any more
  (`MigrationScripts` reads `classpath:db/migration`), so a new `V<n>__*.sql`
  needs no edit to an existing test. Test users come from `testing/TestUsers.kt`
  instead of 20 local `user()` factories. Test containers carry the labels
  `itmo-agents.run`, `itmo-agents.pid` and `itmo-agents.dir`, and
  `scripts/verify.sh leaks` lists the ones a killed test JVM left behind.
- The ISU, Reviews and Gemini clients share `platform/http/OutboundHttpClient`
  for timeouts, the response body limit, the redirect policy and redacted
  failure texts; their timeouts, limits, redirects and failure categories are
  unchanged, and Gemini still goes through the `gemini-proxy` sidecar.

### Client versions

- Backend reads the `X-App-Version` header that apps send from 2.3 on
  (`2.3.0-beta.1 (20291); android; github`) and keeps the last build of each
  device: `POST /api/device/register-device` stores it on the registered
  device, any other bearer request on the caller's one device of that
  platform. Malformed or oversized headers, anonymous and web session requests
  are ignored; an unchanged build is written at most once per
  `itmowidgets.client-version.refresh` (default `1h`).
- Migration `V11__device_app_version.sql`: nullable `devices.app_version`,
  `app_build`, `app_platform`, `app_distribution`, `app_version_seen_at`;
  expand-only, no defaults, no backfill, no table rewrite, so 1.7.0 runs on
  the new schema.
- Admin: `AdminDevice` in `GET /api/admin/users/{isu}` gains `appVersion`,
  `appBuild`, `appPlatform`, `appDistribution`, `appVersionSeenAt`; new
  `GET /api/admin/system/client-versions` counts active devices per build for
  the last 7 and 30 days with an `unknownDevices` bucket for Android 2.2 and
  older. Fixtures `adminUsers_detail`, `adminSystem_clientVersions`.

### App version

- `GET /api/app/version-info` takes an optional `platform` query, `ANDROID` or
  `IOS`; without it (or empty) it answers the Android values as before. Any
  other value is 400 `invalid_request`, which Web uses to detect the feature.
  `GET /api/app/version` and the parameterless call are unchanged.
- iOS values live in `app_settings` under `app.ios.latest`, `app.ios.minimum`
  and `app.ios.note`, falling back to `IOS_APP_VERSION`, `IOS_MIN_APP_VERSION`
  and `IOS_APP_VERSION_NOTE` (`itmowidgets.app.ios.*`), defaults `2.3`, `2.3`
  and empty. No migration.
- Admin `GET` and `PUT /api/admin/system/app-version` take the same `platform`
  query, default `ANDROID`; `AdminAppVersion` keeps its shape. iOS changes are
  audited as `APP_VERSION_CHANGED` with details starting `IOS: `.
- New golden fixture `appVersionInfoIos` (`http/app/appVersionInfoIos.json`,
  `minCore` `1.8.0`: no released Core calls it); the Android fixtures are
  unchanged.

### API description

- `docs/openapi.json` is Backend's route catalog: generated from the
  controllers by `OpenApiSnapshotTest` (springdoc on the test classpath only),
  every route with its `ApiResponse` payload, tagged by feature, and
  regenerated with `scripts/verify.sh openapi`; the build fails when it is
  stale. Clients generate or check their types against it.
- The sealed types are `oneOf` with a discriminator mapping (`SportQueueEntry`
  and `SportQueue` on `type`, `ModerationCaseTarget` on `targetType`), every
  response schema lists all its properties in `required`, and
  `ErrorDetails.code` lists the error codes. No wire change: the JSON, the
  golden fixtures and the `code` strings are unchanged; the codes are one
  `ErrorCode` enum, documented in `docs/contracts/compatibility.md`.

### Push notifications

- Android FCM messages carry `android.priority = high` and a TTL until they stop
  being actionable: sport pushes expire at the entry's eligibility deadline
  (matched lesson end for auto, one hour before start for free, lesson end for
  force free), friendship events 12 hours after `occurredAt`; the TTL is
  clamped to zero and to FCM's 28-day maximum. Messages stay data-only and the
  `data` and `recipient_isu` keys and every FCM fixture are unchanged.

## 1.7.0 — 2026-10-03

Paired with Core 1.7.0 and Android 2.2; MyItmoApi 1.8.2 comes through Core.

### 2026-10-02

- Account deletion on request is a manual runbook without an endpoint:
  `docs/ops/account-deletion.sql` deletes an account by ISU in one transaction
  and moves its published subject links and teacher reviews to a per-deletion
  placeholder user (`isu = -<ISU>`, «Удалённый пользователь», reviews
  anonymous); `docs/ops/account-deletion.md` covers confirmation by web
  sign-in, backup, verification and the answer. `AccountDeletionRunbookTest`
  runs the file with `psql` on the real schema and pins every foreign key to
  `users`.
- The sport catalog no longer drops lessons whose section, teacher or time slot
  MyITMO's filters do not list yet: such a lesson adds the missing entry from its
  own `section_name`, `teacher_fio` or `time_slot_start`/`time_slot_end`, and the
  hourly dictionary refresh later replaces the name. From 2026-09-20 to
  2026-10-01 production skipped 15–40 lessons on every ten-minute refresh until
  the filters caught up (sections 99 and 372 and seven teachers). A lesson is
  still rejected when the reference is missing and its name is unusable.
- A rejected catalog row is logged with its reason, e.g.
  `Sport lesson 123 rejected: date_end is not after date (…)`, instead of a bare
  `IllegalArgumentException`: WARN once per distinct reason per process, DEBUG
  afterwards. The log names fields, catalog IDs and times, never names or a
  teacher's ISU.

### 2026-09-29

- AI summaries of teacher reviews through the Gemini API (free tier, model
  `gemini-3.5-flash-lite` on development). `V10__teacher_summaries.sql` adds
  `teacher_summaries`, the one-row `teacher_summary_state` and the
  `GEMINI_API_KEY` row of `service_credentials` (kind `API_KEY`, replaceable by
  an admin, seeded from `GEMINI_API_KEY` only into an empty row). The input is
  the active Reviews copies and published verified own reviews (at most 60 and
  60 000 characters, at least 3); a run at 05:30 Europe/Moscow or by an admin
  rebuilds teachers whose input hash changed, most reviewed first, within a
  daily request budget counted by the Pacific day. Reviews go to the model as
  data inside a randomly labelled block; the answer is checked by Backend's own
  rules, and a rejected answer keeps the previous summary. Only the Gemini
  client uses the new `gemini-proxy` sidecar (Xray 26.2.6) in the Compose
  stack, which forwards only `generativelanguage.googleapis.com`. New settings:
  `AI_SUMMARY_ENABLED`, `GEMINI_MODEL`, `AI_SUMMARY_DAILY_BUDGET`,
  `AI_SUMMARY_REQUEST_DELAY`, `GEMINI_THINKING_BUDGET`,
  `GEMINI_MAX_OUTPUT_TOKENS`, `GEMINI_PROXY_CONTAINER_NAME`. See
  `docs/ops/ai-summaries.md`.
- `TeacherReviewsResponse.summary` (null without a shown summary) on every
  review route and `GET /api/teachers/summary-levels?isu=…` (1–50 teachers) with
  the tone of shown summaries of confidence `MEDIUM` or `HIGH`.
- Admin API: `GET /api/admin/reviews/summaries`, `POST …/summaries/run`,
  `GET …/summaries/teachers`, `PUT …/summaries/{isu}/hidden` and
  `POST …/summaries/{isu}/regenerate`; the audit actions
  `AI_SUMMARIES_RUN_STARTED`, `AI_SUMMARY_HIDDEN`, `AI_SUMMARY_SHOWN` and
  `AI_SUMMARY_REGENERATION_REQUESTED`; the Gemini key in
  `/api/admin/system/credentials`.
- Only academic pairs (`flow_type_id = 2`) decide who teaches:
  `LessonRepository.existsTeacher` (`knownTeacher`) and `findTeacherFlows` (the
  first candidate flows of the ISU check) ignore other lesson kinds, because a
  My ITMO room booking lists the person who booked the room as its teacher.

- `V8__service_credentials.sql`: one `service_credentials` row per secret
  (`MY_ITMO_REFRESH_TOKEN`, `MY_ITMO_ACCESS_TOKEN`, `MY_ITMO_ID_TOKEN`,
  `ISU_KEYCLOAK_IDENTITY`) with status, expiry, last use, renewal, error and
  source. V8 copies the My ITMO tokens from `my_itmo_storage` without changing
  that table; Backend no longer reads or writes it, and it stays with the tokens
  as of V8 so that an image-only rollback keeps working. Follow-up: drop
  `my_itmo_storage` by a separate migration in the next release.
  `ServiceCredentialStore` replaces `MyItmoTokenStore`, `MyItmoStorage` and
  `MyItmoRepository`; seeds from `MY_ITMO_REFRESH_TOKEN` and the new
  `ISU_KEYCLOAK_IDENTITY` are written only into a row without a value. A sport
  catalog `AUTH` failure marks the refresh token `FAILED` (`AUTH sport`). See
  `docs/ops/service-credentials.md`.
- `GET /api/admin/system/credentials` lists the four rows without values;
  `PUT /api/admin/system/credentials/{key}` replaces the refresh token or the
  ISU cookie (admins only), is audited as `SERVICE_CREDENTIAL_REPLACED` with
  target `credential:<key>` and never returns or logs the value.
- `V9__teacher_reviews.sql`: `teacher_reviews`, `teacher_review_revisions`,
  `teacher_review_votes`, `external_teacher_review_votes`,
  `teacher_review_flows` and the ISU flow cache (`isu_potoks`,
  `isu_potok_teachers`, `isu_potok_members`); `external_teacher_reviews.score`,
  `idx_lessons_teacher`, `TEACHER_REVIEW` and the report reasons `OFFENSIVE`,
  `WRONG_TEACHER` in the moderation checks.
- Own teacher reviews: `PUT`/`DELETE /api/teachers/{isu}/reviews/mine`, one
  review per author and teacher, subject up to 200 and text of 30–3000
  characters, anonymous by default. Every content change is a revision that
  waits for a moderator (`TEACHER_REVIEW` premoderation cannot be turned off);
  anonymity applies at once without a revision. `WRITE_REVIEWS`, `VOTE` and
  `REPORT` restrictions and the daily limits apply.
- Votes +1/−1 on own reviews and on the Reviews copies
  (`PUT /api/reviews/{id}/vote`), reports on own reviews
  (`POST /api/reviews/{id}/report`). Copies keep their votes across syncs.
- `GET /api/teachers/{isu}/reviews` changes its response in this snapshot
  cycle: `external` is replaced by `reviews` (other authors' published reviews
  and active copies in one ranked order: score, date, `COMMUNITY` first) with
  `mine`, `canWrite`, `canVote`, `canReport` and `knownTeacher`. Every review
  route answers with this response. See `docs/contracts/teacher-reviews.md`.
- The ISU check of whether the teacher taught the author: a login with the
  `KEYCLOAK_IDENTITY` cookie, flow teachers and members read with jsoup 1.21.1,
  a cache of numbers only (teachers 30 days, members 1 day), a single-thread
  queue with a 2-second pause, postponements instead of rejections, a daily
  keep-alive login. ISU lists at most 250 members per flow, so authors beyond
  them stay unverified. See `docs/ops/isu-verification.md`.
- The web admin gets teacher review cases (`AdminCaseItem.review`,
  `TeacherReviewTarget` with the teacher's name from My ITMO, never stored) and
  `GET /api/admin/reviews/verification` with the counters of the ISU check.

### 2026-09-28

- `GET /api/teachers/{isu}/reviews` returns `TeacherReviewsResponse` with active
  anonymous Reviews copies, ordered newest first; exact dates precede matching
  before-year dates and undated rows follow them. Bearer and web-session reads
  are supported; anonymous callers get 403, nonpositive ISUs get 400
  `invalid_request_data`, malformed ISUs get 400 `invalid_request`, and unknown
  positive ISUs get an empty list. Internal teacher names, upstream ids, raw
  dates and persistence metadata are not exposed. No new migration; the route
  reads the V7 tables. See `docs/contracts/teacher-reviews.md`.

### 2026-09-24
- Teacher reviews are copied from the Reviews project (`reviews.work.gd`) daily
  at 05:00 Europe/Moscow and on an admin's request, only where
  `REVIEWS_SYNC_ENABLED=true` (development). The registry is checked with its
  ETag; a changed registry fetches every teacher with an ISU number (smaller
  Reviews ids are skipped) and applies the complete snapshot at once, marking
  missing reviews with `removed_at`; any failure applies nothing. NUL
  characters are stripped from the copied strings. See
  `docs/ops/reviews-sync.md`.
- `V7__external_teacher_reviews.sql`: `external_teacher_reviews` and
  `external_review_sync_state`. No read API for the app yet.
- `GET`/`POST /api/admin/reviews/sync` (admins only) return `AdminReviewsSync`;
  `POST` starts a run and is 409 `business_rule_violation` when the sync is
  disabled or already running. A start is audited as `REVIEWS_SYNC_STARTED`
  with target `reviews-sync`.
- Saving another student's link to one's own list is removed: chips are ranked
  by score, so a saved link changed nothing. `PUT /api/links/{id}/saved`,
  `SetLinkSavedRequest` and `SubjectLink.isSaved` are gone;
  `V6__drop_subject_link_saves.sql` drops `subject_link_saves`.
- Web login approved from the phone: `POST /api/web/auth/challenges` returns an
  8-character code (2 minutes, single-use, at most 10 unapproved per address in
  10 minutes, then 429 `rate_limited`); the app previews and approves it with
  its bearer token at `GET /api/users/me/web-login/{code}` and
  `POST /api/users/me/web-login/{challengeId}/approve`; the browser polls
  `GET /api/web/auth/challenges/{id}` with `X-Poll-Secret` and exactly one poll
  sets the `iw_session` cookie (`HttpOnly; Secure; SameSite=Strict; Path=/api`,
  2 hours idle, 12 hours at most). `POST /api/web/auth/logout`,
  `GET /api/web/auth/me` and `GET /api/users/me/roles` are added.
- The cookie authenticates every `/api/**` route when no bearer token is sent;
  cookie requests other than GET/HEAD need `X-Web-Request: 1` (403 `csrf`).
- Role `ADMIN` next to `MODERATOR`; the first admin is granted by SQL.
- Admin API for the web admin under `/api/admin/**`: the moderation queue with
  paging and filters, case details, decisions and restrictions (moderators);
  the moderation policy, user search and details, granting and revoking
  `MODERATOR`, the dashboard, sport refresh health, the app version and the
  audit (admins only). Role changes, policy changes and app version changes
  are recorded in `admin_audit`.
- `PUT /api/moderation/settings` is now admin-only and audited; moderators keep
  reading the settings.
- `/api/app/version` and `/api/app/version-info` read `app.latest`,
  `app.minimum` and `app.note` from `app_settings`, falling back to the
  environment; their responses are unchanged.
- `V5__web_sessions_and_admin.sql`: `ADMIN` in the role check,
  `web_login_challenges`, `web_sessions`, `app_settings`, `admin_audit`.
- A shared link goes to one schedule flow of any depth instead of the fixed
  group and lecture audiences: visibility is `PRIVATE`, `FLOW` or `ALL`, and
  `FLOW` requires a `flowId` among the author's flows of the subject and period
  (otherwise 400 `audience_unavailable`). A viewer sees a `FLOW` link only when
  that exact flow is in their schedule, so a link for `ФИЗ ПИИКТ 3.2.1` stays
  with that lab group and one for `ФИЗ ПИИКТ 3` reaches the whole lecture flow.
- `flowId` is added to `SaveSubjectLinkRequest`, `SubjectLink` and
  `SubjectLinkRevision`; `audienceLabel` is the flow's schedule name.
  `LinkAudience` is now `flowId`, `label`, `typeId`, `depth`, one per flow,
  sorted by depth and then name.
- `FlowMembership.isMember` replaces `sharesAny`; `SubjectFlow` carries `typeId`
  and `depth`. Revisions store the flow, and `subject_link_audience` is gone.
  `V4__subject_links.sql` is edited in place; development link tables are
  recreated.

### 2026-09-23
- Subject links replace the first subject resource iteration, which ran only on
  development as 1.3.0-SNAPSHOT (personal copies, submission versions,
  selections). A link has a category (`SCORES` … `CHAT`, `OTHER`) and a
  visibility: `PRIVATE`, `GROUP`, `FLOW` or `ALL`.
- `GROUP` and `FLOW` reach the author's practice or lecture flows of that
  subject and period. Schedule sync records the flows in `user_subject_flows`;
  `FlowMembership` trusts the uploaded schedule, and intakes with the same group
  name never share links. No flow means 400 `audience_unavailable`.
- Every non-private change is an immutable revision; others see the latest
  approved one. Group and flow links, and public links without premoderation,
  are approved by the policy at once; public links under premoderation wait for
  a moderator, and an edit keeps the old content visible until the decision.
- Lists collapse duplicate URLs, rank group and flow links first, and offer up
  to 10 approved public links of earlier periods for materials, tasks,
  recordings, notes and exam. Votes are -1/0/+1; saving others' links and one
  pin per subject and period are only possible for visible links.
- Routes: `GET /api/subjects/{subjectId}/links`, `PUT`/`DELETE /api/links/{id}`,
  `PUT /api/links/{id}/saved`, `PUT /api/subjects/{subjectId}/links/pin`,
  `PUT /api/links/{id}/vote`, `POST /api/links/{id}/report`. The moderation
  case target is `SubjectLinkTarget`. `GET /api/users/me/resources` is gone.
- Any HTTPS host is accepted; internationalized hosts become Punycode.
  The default daily submission limit is 20 revisions.
- Moderation: reusable cases, immutable decisions (moderator or `POLICY`
  actor), moderator roles, capability restrictions and typed key/value policies
  with a live premoderation switch.
- A single rewritten `V4__subject_links.sql` replaces the earlier V4 and V5;
  development resource tables are recreated rather than migrated.

## 1.2.1 — 2026-09-21

### 2026-09-21
- Every response that carries a user profile now resolves current study groups
  from the MyITMO directory: `GET /api/schedule/lessons/{pairId}/friends`,
  `POST /api/users/lookup`, `GET /api/friends/requests/incoming` and
  `/outgoing`, and the five friendship action responses join the four reads
  decorated since 2026-09-17. Before, a friend on a lesson could show last
  year's group because the ID token lists every group a student ever had.
- When the directory is unavailable, stored groups are returned highest course
  first and then by name, instead of the set's arbitrary order.
- No schema or wire change; clients need nothing.

## 1.2.0 — 2026-09-21

### 2026-09-21
- Production moved to this version on PostgreSQL 17 (fresh cluster, no
  MariaDB import).
- Version `1.2.0` on Core `1.2.0` from Maven Central (no more Maven Local
  snapshot). No schema or API change; 443 tests green.

### 2026-09-20
- `GET /api/schedule/lessons/{pairId}/friends?date=YYYY-MM-DD` lists the
  viewer's accepted friends on one lesson occurrence, filtered by each friend's
  schedule audience. `GET /api/schedule/lessons/{pairId}/users`, which listed
  every visible attendee without checking that the caller attends, is removed.

### 2026-09-17
- Friend-list and profile reads now use current MyITMO education rather than
  historical ID-token groups. Parallel programs are preserved, viewer access is
  unchanged, and bounded caching retains known data during upstream outages.
- `UserData.name` is empty, not `Нет данных`, while the owner's identity is
  still unpublished; clients render the placeholder.

### 2026-09-16
- Viewer-scoped friends lists with independent ALL / FRIENDS / NOBODY privacy;
  V3 defaults friends visibility to ALL for existing and new accounts.
- Sport queues no longer reserve notification attempts for owners without a
  registered device; such entries keep waiting instead of reaching
  `GAVE_UP_NOTIFYING` unheard.
- Friendship notifications: `FriendService` returns notification intents,
  `UserProfileService.act` delivers them after commit on a dedicated executor,
  the payload is rechecked against the current relationship. FCM messages carry
  `recipient_isu` next to the `data` envelope.

### 2026-09-15
- Explicit friendships: one row per pair with `PENDING`/`ACCEPTED`, routes
  `POST /api/friends/{isu}/request|accept|reject|cancel`, `DELETE /api/friends/{isu}`,
  `GET /api/friends`, `GET /api/users/{isu}`, `POST /api/users/lookup`.
  `V2__friendships.sql` converts legacy `friend_requests`.
- `GET /api/sport/users/{isu}/bookings` also returns pending queue entries.
- Development database recreated on V1 + V2; V1 declared immutable.

### 2026-09-09 — 2026-09-14
- PostgreSQL 17 with Flyway and Hibernate validation; Testcontainers suites for
  migrations, native mutations, startup and concurrency.
- Sport automation hardened: owner row locks, frozen forecast with match key,
  short transactions, after-commit best-effort delivery, safe refresh outcomes,
  technical log retention, online and external venues.
- Independent privacy audiences (`ALL`/`FRIENDS`/`NOBODY`) and viewer-scoped
  capabilities; `GET /api/app/version-info`.

## 1.1.6
- Last MariaDB release with reciprocal friend requests and boolean privacy.
