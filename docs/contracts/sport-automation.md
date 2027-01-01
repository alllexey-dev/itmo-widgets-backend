# Sport automation

Wire changes follow the [compatibility rule](compatibility.md).

Backend coordinates forecast (`auto`) and free-place (`free`) queues and tells
devices through FCM when to attempt a booking. A queue entry, a reserved attempt
or an observed free place is never a confirmed university booking; confirmed
lesson IDs come from booking synchronization. Access to other users' sport data
follows [privacy](privacy.md); message shapes are in [notifications](notifications.md).

The queues themselves are a closed module
([development](../development.md#sport-queues)): this page is its contract with
clients. A build without it answers 404 on the queue routes, lists no pending
entries and keeps the catalog, bookings and everything else.

## Routes

All routes require authentication; identity comes from the authenticated UUID.
Responses use the `ApiResponse<T>` envelope. Entries carry the `type` property
`free` or `auto`; mutations of another owner's entry are rejected.

| Route | Body | Response data |
|---|---|---|
| `POST /api/sport/sign/sync` | `List<Long>`, the caller's confirmed lesson IDs, at most 500 (more is 400 `invalid_request_data`) | `String` |
| `GET /api/sport/users/{isu}/bookings` | — | `UserSportBookingsResponse` ([privacy](privacy.md)) |
| `GET /api/sport/friends/sport-bookings` | — | `FriendsSportBookingsResponse {bookings: List<FriendSportBooking>}` |
| `GET /api/sport/auto-sign/limits` | — | `SportAutoSignLimits {limit, available, nextAvailableAt}` |
| `GET /api/sport/auto-sign/forecast` | - | `List<SportForecastLesson>`, see [forecast](#forecast) |
| `GET /api/sport/auto-sign/entry/my` | — | `List<SportAutoSignEntry>` |
| `POST /api/sport/auto-sign/entry/create` | `SportAutoSignRequest {prototypeLessonId}` | `SportAutoSignEntry` |
| `POST /api/sport/auto-sign/entry/{id}/cancel` | — | `String` |
| `POST /api/sport/auto-sign/lesson/{lessonId}/cancel` | — | `String`; cancels every auto entry matched to that real lesson |
| `POST /api/sport/auto-sign/entry/{id}/mark-satisfied` | — | `String` |
| `POST /api/sport/auto-sign/lesson/{lessonId}/mark-satisfied` | — | `String`; satisfies every auto entry matched to that real lesson |
| `POST /api/sport/auto-sign/queue/current` | — | `List<SportAutoSignQueue>`; a read, kept as `POST` for released clients |
| `GET /api/sport/free-sign/entry/my` | — | `List<SportFreeSignEntry>` |
| `POST /api/sport/free-sign/entry/create` | `SportFreeSignRequest {lessonId, forceSign}` | `SportFreeSignEntry` |
| `POST /api/sport/free-sign/entry/{id}/cancel` | — | `String` |
| `POST /api/sport/free-sign/lesson/{lessonId}/cancel` | — | `String` |
| `POST /api/sport/free-sign/entry/{id}/mark-satisfied` | — | `String` |
| `POST /api/sport/free-sign/lesson/{lessonId}/mark-satisfied` | — | `String` |
| `GET /api/sport/free-sign/queue/current` | — | `List<SportFreeSignQueue>` |
| `GET /api/sport/sections/my` | — | `List<MySportSection>`, the caller's active [sections](#sections) |
| `GET /api/sport/sections/slots?lessonIds=1,2` | — | `List<SportSectionSlot>`, at most 50 IDs; lessons without a provable venue or of a type that does not repeat are left out |
| `POST /api/sport/sections/create` | `SportSectionRequest {lessonId}` | `MySportSection`; repeating it returns the active one |
| `POST /api/sport/sections/{id}/occurrence` | `SportSectionOccurrenceRequest {start, skipped}` | `MySportSection` |
| `POST /api/sport/sections/{id}/stop` | — | `String` |
| `POST /api/sport/attempts/report` | `SportAttemptReportRequest`, see [attempt reports](#attempt-reports) | `String`; the app's ITMO.ID bearer only |

Booking sync replaces the caller's future confirmed bookings with the list and
updates both queue types under the owner lock; it does not depend on any
audience. The friends feed lists confirmed bookings (`entry = null`) and waiting
or notified queue entries of accepted friends whose sport audience admits the
caller; an auto entry appears under its prototype lesson ID. The
`queue/current` lists carry lesson IDs and counts, never owners.

## Ownership, identity, and quota

- Every queue mutation locks the owner's `users` row first with a scalar
  `SELECT id ... FOR UPDATE`, then reloads queue state. Create, cancel, satisfy,
  booking sync, expiry, attempt reservation, and transfer share this ordering.
  Unrelated owners do not share an application-wide lock.
- Scheduler discovery returns entry/owner IDs, not managed entities. An old
  candidate cannot overwrite a subsequently committed cancellation or satisfaction.
- PostgreSQL partial unique indexes allow one **non-cancelled** auto entry per
  `(user_id, prototype_lesson_id)` and one free entry per `(user_id, lesson_id)`.
  They cover every status, including terminal entries, not only `WAITING`.
- Repeated creation returns the existing `WAITING`/`NOTIFIED` entry. Auto checks
  this before quota admission. A terminal predecessor is cancelled and flushed
  before a replacement is inserted; history is retained. Repeating cancellation
  preserves its original timestamp. Foreign-owner mutations are rejected.
- Distinct prototypes may resolve to the same real lesson. Operations by real
  lesson ID satisfy or cancel all matching auto entries, not an arbitrary one.

The auto quota is one monthly limit for every user: the `app_settings` key
`sport.auto_sign_limit`, 10 while it is absent, which an admin edits on the web
admin's "Система" page
([`/api/admin/system/sport/settings`](admin.md#system)). It is an integer
`0..100`; 0 stops new auto entries and section occurrences (`LIMIT`) for
everybody while queued entries keep their turn, and a stored value outside the
range (only SQL can write one) counts as 10. A change applies to everyone at
once, without a cache, and is audited. `limit` in `SportAutoSignLimits` is this
value. The per-user `user_settings.auto_sign_limit` is retired: Backend no
longer reads it. It stays, `NOT NULL` with its check, because the images before
V29 read it and a rollback must stay image-only
([migrations](../ops/database.md#migrations)); V29 makes its SQL default 10, so
users created after it get 10 there too. Usage counts non-cancelled `WAITING` entries,
regardless of age, plus entries whose first reserved notification attempt falls
within the last 30 days. An entry meeting both conditions is counted once.
Cancellation before the first attempt releases a waiting slot; cancellation after
an attempt does not erase its rolling-window usage. Admission and insertion run
under the same owner lock, so concurrent requests cannot both spend the last
slot. `nextAvailableAt` is an estimate based on the oldest counted entry, not a
promise that a still-waiting entry will stop counting on that date.

## Forecast

My ITMO publishes lessons 14 days ahead. `GET /api/sport/auto-sign/forecast`
lists the lessons Backend expects in the two weeks after that: `prototypeLessonId`,
the published lesson two weeks earlier, and the expected `start` and `end`.
Section, teacher, room and levels are the prototype's. `POST
/api/sport/auto-sign/entry/create` with the prototype's ID queues for the expected
lesson.

- The list is an estimate: a lesson may be missing from it, and an expected one
  may still be cancelled or moved. A client shows no other unpublished lesson.
- Auto-sign waits for a lesson with the prototype's section, teacher, place,
  levels, type and time slot, exactly two weeks later. A prototype whose lesson
  is known not to come, or of a type that does not repeat, is refused with 409
  `business_rule_violation`.
- Sport terms (`sport_terms`) come from My ITMO with the hourly dictionaries.

## Live catalog

Catalog refresh updates all accepted incoming IDs, including known lessons and
existing dictionary names/time slots. It preserves lesson identity and references
from queues, bookings, and update history. Validation and trimming happen before
a known entity is changed. Invalid rows do not overwrite it; the first valid
occurrence of a duplicated ID wins. `lastSeenAt` advances only for accepted rows.

Missing rows, a partial response, and a valid empty response are **not evidence
of cancellation** and never delete absent catalog lessons. Section/teacher/slot
references need a dictionary entry, but the filters list a new section or
teacher days after its lessons appear. A lesson whose section, teacher or slot
is not in the dictionary adds it from its own `section_name`, `teacher_fio` or
`time_slot_start`/`time_slot_end`; existing entries are never renamed from
lesson fields, and the hourly refresh later replaces the derived name with the
filters' wording. Only a missing reference without a usable name rejects the
lesson. My ITMO sends some lessons with a `date_end` on the wrong date (a weekly
series ending two days before it starts): an end not after `date` or on another
Moscow date is rebuilt on the start's Moscow date from `time_slot_end`, else the
raw end's Moscow time of day, and kept if it is 15 minutes to 6 hours after the
start; otherwise the row is rejected. This is the MyItmoApi 2.1.1
`normalizedSportLessonEnd` rule. A normalized lesson is logged as `Sport lesson
<id> date_end normalized from <raw> to <end>` at INFO once per lesson per
process and at DEBUG afterwards. A rejected row is logged as `Sport <kind> [<id>] rejected: <reason>`
(field names, catalog IDs and times, never names or a teacher's ISU) at WARN
once per distinct reason per process and at DEBUG afterwards; the per-run count
is `skipped_lessons`. Building filter options are not a
venue dictionary: raw nullable `sport_lessons.building_id` has no foreign key to
`sport_buildings`, and the frozen `target_building_id` preserves the same nullable
value. Core `SportLessonDto.buildingId` is nullable; the coordinated Android mapper
preserves it. No raw venue is replaced by category 0 or -1 for storage/matching.

Observed on 2026-09-09: the four upstream building filter categories omitted
231 valid lessons on external/other venues, while 41 online lessons used null
building ID and room ID -1. Those rows must be retained, including their original
room names/addresses. The Android filter groups unlisted offline venues under
Other and explicitly online rooms under Online without mutating raw IDs.

## Attempts

An entry allows at most 50 attempts. Each goes to one executor: the owner's
[self-hosted agent](connections.md#who-books-a-sport-place) when one is live for
`sport`, else the devices. An attempt is reserved only when somebody can receive
it. There is no exactly-once delivery promise.

### Retry intervals

The latest attempt's report decides when the next one may come: soon after `FULL`
or `REJECTED`, later after a failure or without a report. An alerting iPhone gets
a longer minimum interval ([delivery options](notifications.md#ios-delivery-options)).
A stored `BOOKED` takes precedence over all retries.

### Deadlines

- Auto: before the expected lesson's end, and before the matched real lesson ends.
- Non-force free: before one hour prior to lesson start.
- Force free: before lesson end; force does not extend past the end.

Free creation admits lessons until their end. Catalog lessons refresh every ten
minutes; dictionaries and expiry run hourly.

## Sections

A section is auto-sign for the auto-sign: a user subscribes to a **slot**, the
same lesson every two weeks, and Backend queues each occurrence for them through
an ordinary auto entry.

- **Subscribing.** Only from a lesson the caller is booked on; lessons of a type
  that does not repeat or without a provable venue have no slot. One active
  subscription per user and slot.
- **Occurrences.** `QUEUED` (with the entry), `LIMIT` (the monthly limit had no
  free slot; the place in the section stays) or `SKIPPED`. `POST .../occurrence`
  with `skipped = true` turns one date off and `false` turns it back on.
- **Cap.** A slot admits a share of the lesson's places
  (`SPORT_SECTION_CAP_SHARE`, default `0.5`); a full one refuses new subscribers
  (`409`, `full = true`).
- **Visibility.** `MySportSection` carries up to three next predicted dates, none after the term, with
  their state and entry, the caller's `place` and the slot's `subscribers`.
  `SportSectionSlot` gives a lesson's subscriber count, the cap, `full` and the
  caller's own place. Responses never name or count anything per other user.
- **Ending.** `stop` ends a subscription; entries already queued stay ordinary
  queues. A slot without new lessons ends with `EXPIRED`.

## Attempt reports

Reports from the owner's devices inform [retries](#retry-intervals). A newly
stored `BOOKED` for a push immediately satisfies that exact entry under the
owner lock, including the final attempt. It cannot revive a cancelled or
expired entry, affect a replacement entry for the same lesson, create an
official booking, or change quota or attempt counters. A report ignored as a
duplicate or over the per-attempt limit has no effect. An agent uses
`mark-satisfied` or an [explicit refusal](#agent-refusals); an ordinary
`cancel` is never evidence of a refusal. A phone report cannot settle an agent attempt.
Booking sync remains authoritative for the list of confirmed bookings.

**Reservations.** Every reserved attempt writes one `sport_attempts` row in the
transaction that reserves it: `queue` (`AUTO`, `FREE`), `entry_id`, `attempt`
(the attempt number), `user_id`, `lesson_id`, `executor` (`PUSH` to the devices
or `AGENT`, the owner's self-hosted agent) and `reserved_at`. A rolled back
reservation leaves no row. The attempt's key is
`sport-<auto|free>:<entryId>:<attempt>`, for example `sport-free:42:3`: the
push's FCM data key `attempt` and the agent event's `id`.

**`POST /api/sport/attempts/report`.** The app's ITMO.ID bearer only (the
`Authorization` header the app and the iOS notification service extension
already send to `mark-satisfied`); every connection, the web included, gets 403
`access_denied` (the connection route policy, `internal/feature/connections/policy.go`). One report per attempt per device:

| Field | Type | Rule |
|---|---|---|
| `attempt` | string, required | the push's `attempt` key as received, at most 64 characters |
| `lessonId` | long, required | the lesson of the push; must be the attempt's |
| `outcome` | enum, required | `BOOKED` (My ITMO booked), `REJECTED` (My ITMO refused explicitly), `FULL` (no place left), `FAILED` (no answer from My ITMO, see `reason`), `SKIPPED` (the device decided not to book, see `reason`) |
| `reason` | string or null | a short machine code, `[a-z0-9_]{1,32}`, stored as sent; an open set |
| `receivedAt` | date-time, required | when FCM handed the message to the app, device clock |
| `startedAt` | date-time or null | when the booking work started, device clock; null when it never started |
| `finishedAt` | date-time, required | when the device was done with the attempt, device clock |
| `priority` | enum or null | the FCM priority the message arrived with: `HIGH`, `NORMAL`, `UNKNOWN` (Android `RemoteMessage.getPriority()`); null or absent on iOS and in apps that do not send it |
| `originalPriority` | enum or null | the FCM priority the message was sent with, same values (`getOriginalPriority()`); null or absent likewise |

Initial reason codes: `network` (no connection), `timeout` (My ITMO did not
answer in time), `auth` (the My ITMO session could not be refreshed),
`myitmo_error` (My ITMO answered with an unexpected error), `lesson_ended`,
`signed_out`, `other_account` (`recipient_isu` is not the signed-in user),
`opt_out` (the user turned sport pushes or auto-sign off), `malformed` (the push
could not be read), `already_booked` (with `SKIPPED`: My ITMO refused the
lesson, but the student's personal calendar has it already, booked by another
device or by hand; the app marks the entry satisfied). A client may send
another code; Backend stores it.

Answers:

| Case | Answer |
|---|---|
| Stored, or a repeat of a stored report | 200 `ApiResponse<String>` `Report recorded` |
| The attempt is unknown, not the caller's, or gone by retention | 404 `not_found`, the same for all three |
| `attempt` is not a key Backend issues, `reason` breaks its rule, `lessonId` is not the attempt's lesson, or an instant is outside 2000-2100 | 400 `invalid_request_data` |
| A required field is missing, or `outcome`, `priority` or `originalPriority` is an unknown name (names are case-sensitive) | 400 `invalid_request` |
| No bearer | 401 `unauthorized` |

- **Device clocks.** The three instants are stored as sent (as instants; the
  offset is not kept), together with `reported_at`, Backend's own time of the
  report. A clock that is off is never a reason to refuse: only a value no clock
  shows (before 2000 or from 2100 on) is 400. Their order is not checked.
- **Priorities.** Backend sends every sport push with Android priority `high`,
  but FCM may deliver it as normal when an app often shows no notification for
  high-priority messages; a normal message reaches a dozing phone only at a
  maintenance window, before any app code runs. `originalPriority` `HIGH` with
  `priority` `NORMAL` is such a downgrade. Both are request-only enums
  ([compatibility](compatibility.md#allowed)): Android's three constants are the
  whole set, a client maps anything else to `UNKNOWN`. They are stored as sent,
  each independently.
- **Who reported.** The report stores the app's install id, platform and
  version from `X-Client` when it names an app (`kind=android|ios`), else the
  platform and version of `X-App-Version` without an install id
  ([clients](clients.md#the-x-client-header)).
- **One per device.** A report is kept per attempt and install id: a repeat
  from the same install answers 200 and keeps the first report unchanged. Two
  installs of the user (two phones) keep a report each. Reports without an
  install id share one slot per attempt: the first is kept. At most 5 reports
  are kept per attempt; more answer 200 and are not stored.
- **Agent attempts.** An `AGENT` reservation gets no device report. Agents
  confirm bookings with `mark-satisfied`, report explicit refusals separately
  and acknowledge events with the next poll's `after`
  ([connected clients](connections.md#events)).
- **Counting.** Reservations and reports are also counted per day
  ([server statistics](server-statistics.md#what-is-counted)): reserved push
  attempts minus first reports is the number of attempts no device reported.
- **Retention.** Attempts are technical logs: a daily job at 04:25
  Europe/Moscow deletes those reserved more than
  `SPORT_ATTEMPT_RETENTION_DAYS` (default 30) days ago with their reports, in
  batches of `TECHNICAL_LOG_RETENTION_BATCH_SIZE` (default 1000). Account deletion deletes them
  ([account deletion](../ops/account-deletion.md)).
- **Logs.** Nothing about a report is logged; the stored row holds no token,
  name or payload.

### Agent refusals

`POST /api/client/sport/attempts/rejected` accepts
`{"attempt":"sport-free:11:1","lessonId":9001}`. The attempt is the event's
exact `id`. Send this only for a definitive My ITMO refusal, after ruling
out a booking that already succeeded. Do not send a reason. Full capacity,
loss of session, transport failures and user cancellations are not refusals.

- Only the active self-hosted `itmo-widgets-agent` with `sport`, live
  My ITMO refresh access, a current poll and the same approval as on
  authentication may report. Approval must precede or equal the reservation.
  The owner's unexpired event must match the attempt and queue. Events are
  per owner, not per connection: this is an agent assertion, not a My ITMO
  receipt or proof of which of the owner's agents executed the attempt.
- An invalid key or non-positive lesson id is 400. A foreign, unknown,
  mismatched or device attempt is 404. Missing authorisation or event is 403.
- Under the owner lock only the current `AGENT` reservation for that entry,
  number, timestamp and lesson can cancel it. The entry must be `NOTIFIED`
  or just have reached `GAVE_UP_NOTIFYING` on its exact last attempt.
  The original event, the 15-minute agent interval and the actual eligibility
  deadline must still hold. A changed auto match, a confirmed booking,
  cancellation, satisfaction, expiry or replacement prevents the transition.
- Success returns `data: {}`, including an obsolete or repeated report while
  still authorised. Only a committed cancellation triggers one best-effort
  [notification](notifications.md) to the owner's devices. There is no
  device report, quota change, extra attempt or retry of the notification.
- Deploy Backend before the updated agent. Old agents keep sending a
  lesson-wide `cancel` without this alert. A newer agent on an older Backend
  must treat an unsupported route (403 under the previous agent policy) or
  failed report as unconfirmed, never fall back to cancelling a whole lesson.
  The existing queue rules still apply.

## One active instance

Backend may run as several processes against one database, but only the
active one, the holder of the leader lease
([multi-node](../go-rewrite/multi-node.md#leader-lease)), runs the sport jobs.
Two consequences are load bearing rather than incidental:

- Every sport job runs only on the leader and checks the lease before every My
  ITMO call, push or agent event, and fences the transactions it acts on, so a
  second process never reserves or delivers an attempt for the same entry.
  Per-owner row locks keep each individual transition correct.
- The polling backoff and the time of the next forecast pass are local to
  the process. A new leader can check both queues immediately. Attempts and
  their timestamps survive a restart or failover in PostgreSQL.

A single host stays the default: `deploy/compose.yaml` runs one backend
container, which always holds the lease.
