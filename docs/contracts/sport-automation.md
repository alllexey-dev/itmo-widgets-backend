# Sport automation

Wire changes follow the [compatibility rule](compatibility.md).

Backend coordinates forecast (`auto`) and free-place (`free`) queues and tells
devices through FCM when to attempt a booking. A queue entry, a reserved attempt
or an observed free place is never a confirmed university booking; confirmed
lesson IDs come from booking synchronization. Access to other users' sport data
follows [privacy](privacy.md); message shapes are in [notifications](notifications.md).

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

## Frozen forecast and live catalog

Auto creation stores 13 immutable prototype fields: section ID/name/level,
lesson level, type ID, time-slot ID, building ID, teacher ISU/name, room ID/name,
and start/end. The prototype foreign key preserves origin; later catalog or
reference-name changes do not rewrite this snapshot. `targetLesson` retains the
original prototype dates; the predicted occurrence is exactly two weeks later.

The two-week offset is applied exactly once, when the snapshot freezes:
`predicted_starts_at`/`predicted_ends_at` hold the predicted occurrence and no
reader re-derives them. Alongside them the snapshot freezes `match_key`, the
canonical identity of the predicted lesson, produced by the queue rules
(`internal/feature/sport/queue/rules.go`). That file is the only definition of the rule: persistence compares keys and never
restates the predicate, so a rule change cannot leave a query behind. A forecast
whose location proves nothing is stored with a NULL key, which SQL equality
already refuses to match.

Only a timetable lesson, My ITMO lesson type 2, is a prototype
(`repeats` in the queue rules): auto creation and section creation from any other
type are refused, and such a lesson has no match key and no slot. In the
autumn 2026 catalog a type 2 lesson had its exact repeat two weeks later in
97% of cases; the extra lessons of the term's first two weeks (type 5, 458 of
them) and the one-off type 1 lessons had one in 1 of 489.

A real lesson must match section, teacher, building, room, both levels, type,
time slot, and **both** start and end shifted by two weeks. Labels are retained
for display, not used as identity. Offline matching requires the same positive
raw building ID and positive room ID, independent of filter membership. Explicit
online rooms (`room_id = -1`) match one another when both building IDs are null
or -1; null alone never proves online. Building 0 is a filter category, not a
location. Ambiguous/contradictory locations remain in the catalog and may use
free queues by actual lesson ID, but cannot create or match a forecast. After
binding, `realLessonId` stays fixed. Current metadata is checked again before a
notification: an incompatible catalog change suppresses sending rather than
silently moving the entry to another lesson.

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
Known non-negative
capacity, including zero, is passed to reconciliation. Missing/negative capacity
still permits valid metadata updates but does not invent a queue opportunity.

## Reconciliation, transfer, and ordering

Candidate order is FIFO by `createdAt`, then entry ID. Per-run opportunity
budgets are deliberately different:

| Pass | Policy for one lesson |
|---|---|
| Unresolved forecasts | Reserve at most `max(available - 1, 0)` auto attempts; transfer remaining eligible forecasts to free queues. |
| Already-bound auto entries | Reserve at most `available` eligible attempts. |
| Free queue | Reserve at most `available` eligible attempts in FIFO order. |

Ineligible/debounced candidates do not spend an opportunity, and neither does an
owner with no registered device a push can reach and no
[self-hosted agent](connections.md#who-books-a-sport-place) live for `sport`: the entry keeps waiting, its
counters untouched, until such a registration appears. A committed reservation does spend the opportunity
even if delivery then fails. These are scheduling budgets, not reservations in
MyITMO and not an exactly-once or global capacity guarantee across concurrent
scheduler invocations.

Auto-to-free transfer runs in one owner-locked transaction:

| Outcome | Result |
|---|---|
| `CREATED` | Create a non-force free entry; bind and expire the auto entry. |
| `EXISTING` | Keep the active existing free entry; bind and expire auto. |
| `ALREADY_SATISFIED` | Keep the existing booking/satisfied free state; bind and satisfy auto. |
| `LESSON_ENDED` | Create no free entry; bind and expire auto. |
| Obsolete candidate | No change: cancelled, terminal, already-bound, missing, or no longer matching. |

Expected outcomes are values, not exceptions that mark the transaction
rollback-only. A genuine persistence error rolls back that owner's transfer and
is isolated from other candidates and the already-committed catalog. Unresolved
forecasts are revisited for **known** lesson IDs too, including zero capacity,
on subsequent catalog/limit passes; retry does not depend on inserting a new
catalog row. A successful transfer is not recreated on the next pass.

## Short transactions and best-effort delivery

HTTP fetching happens outside database transactions. Catalog data and its
`SUCCESS`/`PARTIAL` statistics commit together before queue processing. A failed
catalog transaction keeps the prior data; a separate transaction attempts to
record `FAILED`. Queue errors cannot retroactively change a catalog result.

Notification processing uses this boundary:

1. Lock the owner and reload current queue state in a short transaction.
2. For auto entries, check stored confirmed bookings before reserving an attempt;
   an existing booking satisfies the entry without consuming an attempt. Transfer
   performs the same booking check. Booking sync also updates both queue types
   under the owner lock, so committed satisfaction wins over an old candidate.
3. Check matching, cancellation, status, deadline, registered devices, debounce,
   and attempt limit, and decide the executor: the owner's agent when one is live
   for `sport`, else the devices. Increment attempts, set first/last-attempt
   timestamps and write the attempt's `sport_attempts` row
   ([attempt reports](#attempt-reports)) in the same transaction; return an
   immutable payload intent only after the transaction commits.
4. In a fresh read transaction, recheck that the exact reserved attempt is still
   current. Auto delivery additionally rechecks matching and stored bookings.
   Then the executor recorded with the reservation gets the attempt, one executor
   per attempt: an agent gets it as an event with the id
   `sport-<kind>:<entryId>:<attempt>` and the devices get no sport push; the
   devices get the push with the same key in the FCM data key `attempt`
   ([notifications](notifications.md#message-shape)). Load immutable device
   targets, then call FCM with no database transaction open. An agent that stops
   being live between the reservation and the delivery (milliseconds apart) still
   gets the event; it waits in its log until the event expires.
5. Never merge the old queue entity after FCM. Remove an `UNREGISTERED` device
   only if its ID and token still match, so cleanup cannot delete a replacement
   registration. Diagnostics omit tokens, response payloads, and raw exceptions.

New entries allow at most 50 **committed attempts**, not successful FCM
deliveries or booking confirmations. Existing entries keep their stored cap.
This is independent of the rolling quota on creating auto entries. An
attempt is reserved only when the owner has at least one registered device a
push can reach, or an agent live for `sport` ([agents](connections.md#who-books-a-sport-place)) (every device but an iOS one with alerts turned off, see
[device registration](notifications.md#device-registration)); a user whose
application never registered, whose devices were all removed as unregistered, or
whose only device is an iPhone with alerts off, cannot exhaust the limit without
ever receiving a message.
The final reservation sets `GAVE_UP_NOTIFYING`; that final intent may still be
sent, but no further attempt is scheduled. Five consecutive pushes without a
report also stop the entry after the fifth has had two minutes to answer.
A report from any installation breaks this streak, as does a reservation for
an agent. Missing reservation history does not prove a streak. The check runs
before a retry and once a minute even if the lesson stays full.

### Retry intervals

Only the latest reservation of this entry, owner and lesson can shorten the
wait. Use the last device report by server receipt time (then row id), not
the phone's clock. Intervals run from the reservation.

| Result received within two minutes | Earliest next attempt if places are still available |
|---|---|
| `FULL` or `REJECTED` | On the next limits pass |
| `FAILED` with `network`, `timeout` or `myitmo_error` | After one minute |
| Other failure, skipped, no report, late report or agent execution | After 15 minutes |

A new push to any [alerting iPhone](notifications.md#ios-delivery-options)
has a five-minute minimum interval, even if an Android phone reported the
outcome. A stored `BOOKED` from any push of that entry takes precedence over
all retries, even when late. A retry also needs an active entry and a live
executor and must meet the same deadline and place budget as a first attempt.

There is no durable outbox and no exactly-once delivery promise. If the process
stops after committing a reservation but before FCM, that attempt can be lost.
Later eligible ticks can retry after debounce while attempts remain; if the lost
reservation was the last attempt, there is no automatic recovery send. Device or
network failures do not roll back spent attempts. Cancellation after the final
eligibility check cannot recall an in-flight send.

## Deadlines and cadence

Academic comparisons use the injected Moscow clock; elapsed update duration uses
a monotonic timer. Eligibility is strict at the deadline:

- Auto: before the frozen prototype end plus two weeks, and before the matched
  real lesson ends.
- Non-force free: before one hour prior to lesson start.
- Force free: before lesson end; force does not extend past the end.

Free creation admits lessons until their end. A non-force entry created after its
notification deadline may therefore be immediately expired during processing.
Preparation checks deadlines itself; correctness does not depend on hourly
cleanup already having run.

Catalog lessons refresh every ten minutes; dictionaries and expiry run hourly.
The leader polls limits three seconds after the previous run ends. An upstream
failure delays the next request by 3, 6, 12, 24, 48, then 60 seconds until a
successful read resets the delay. The limits and catalog jobs cannot overlap.
If a poll is running when the lesson refresh is due, the refresh waits for
the group instead of losing the ten-minute slot. Lease loss clears that wait.
The first successful read and at most one per minute thereafter revisit
unresolved forecasts. Each successful pass serves the bound-auto queue,
then any due forecast reconciliation, then the free queue from the same
answer. A just-bound forecast cannot retry on that answer. The budgets above are per queue, not a
guarantee that the place will still be free when a device tries to book it.

## Sections

A section is auto-sign for the auto-sign: a user subscribes to a **slot**, the
same lesson every two weeks, and Backend queues each occurrence for them through
an ordinary auto entry. Limits, forecast matching, transfer to free queues,
delivery, agents and booking sync then apply to that entry unchanged; a section
never books or notifies by itself.

- **Slot.** `slotKey` of the queue rules is the forecast match key with the dates
  reduced to the start's phase in the 14-day period and the duration. Two
  lessons share a slot exactly when one is the other's forecast prototype
  shifted by whole periods; Moscow has no DST, so the phase is a weekday, a time
  and a week parity. A lesson without a provable venue, or of a type other
  than 2, has no slot.
- **Subscribing.** Only from a lesson the caller is booked on: a stored booking
  or a satisfied auto/free entry not yet confirmed by sync. One active
  subscription per user and slot (`sport_slot_subscriptions`); subscribing
  again from any lesson of the slot returns it.
- **When an occurrence opens.** Auto-sign for an occurrence is possible as soon
  as its prototype, the slot's lesson two weeks earlier, is in the catalog: My
  ITMO publishes about two weeks ahead, so an occurrence opens about four weeks
  before it starts. Subscribing opens the occurrence after the booked lesson at
  once; every catalog refresh then opens the next one when its prototype
  appears, before forecast reconciliation of the same pass.
- **Section queue.** A slot's subscribers are a queue in `(created_at, id)`
  order; the pass handles them in that order, so their entries for one
  occurrence enter the auto-sign queue in subscription order. Each one is
  queued only while their monthly limit has a free slot; otherwise the
  occurrence is recorded as `LIMIT` and not retried, and the subscriber keeps
  their place for the next occurrence. The user's own non-cancelled entry for
  the same prototype is adopted instead of a second one.
- **One row per occurrence.** `sport_slot_occurrences` is unique per
  subscription and start: `QUEUED` (with the entry), `LIMIT`, or `SKIPPED`.
  An occurrence is never handled twice.
- **Skipping one date.** `POST .../occurrence` with `skipped = true` turns one
  predicted occurrence off: a queued entry is cancelled, a date not opened yet
  is never queued; the subscription and its place stay. `skipped = false`
  queues an opened date again (limit permitting) or forgets the skip of one not
  opened yet. Only future dates of the section's own slot are accepted.
- **Visibility.** `MySportSection` carries the next three predicted dates with
  their state and entry, the caller's `place` and the slot's `subscribers`.
  `SportSectionSlot` gives a lesson's subscriber count, the cap, `full` and the
  caller's own place. Responses never name or count anything per other user.
- **Cap.** A slot admits `ceil(places x SPORT_SECTION_CAP_SHARE)`
  subscribers, at least one when the lesson has places
  (default `0.5`), where places is the lesson's total
  `limit` from the limits pass (`sport_lessons.places_limit`). Section
  subscribers are queued weeks before anyone else, so half the places stay for
  students who book or queue one date at a time. A full slot refuses new
  subscribers (`409`, `full = true`); there is no waitlist, a refused user can
  still queue single dates. The cap gates new subscriptions only; while the
  places are unknown there is no cap.
- **Order against manual entries.** The queue order (`internal/feature/sport/queue/order.go`) orders one lesson's
  auto queue for attempts, the transfer to the free queue and the positions
  every route shows. The default (`SPORT_SECTION_QUEUE_ORDER=alternating`)
  alternates 1:1: section entries
  and manual entries, each side in FIFO order, a section entry first; when one
  side runs out the other goes on. A manual user who joins late takes the next
  manual turn, so subscribers' positions can move back. `fifo` restores plain
  FIFO by entry time.
- **Positions.** `SportSectionDate.position`/`total` of a queued, still waiting
  date are the entry's place in that lesson's auto queue in the same order as
  `GET /api/sport/auto-sign/entry/my`.
- **Ending.** `stop` ends a subscription; entries already queued stay ordinary
  queues. A slot that published no prototype for two periods after its latest
  opened occurrence (a term ended, the lesson moved) ends with `EXPIRED`.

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
