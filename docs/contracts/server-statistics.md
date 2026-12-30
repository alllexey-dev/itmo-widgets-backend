# Server statistics

What Backend sees happen and does not store otherwise, counted per day: pairing
steps, pushes, sport attempts and their reports, My ITMO calls, friendship
changes and HTTP answers. The admin
statistics read them; nothing else does.

## Storage

`stats_daily` (`V31__stat_daily.sql`) holds one row per Europe/Moscow day,
metric and two labels:

| Column | Holds |
|---|---|
| `day` | the Moscow date at the moment of the event |
| `metric` | the metric name, below |
| `dim1`, `dim2` | two labels from code; `dim2` is empty for a metric with one |
| `value` | the count |

Counts add up in memory and are added to their rows (`INSERT ... ON CONFLICT
DO UPDATE SET value = value + excluded.value`) once a minute and on shutdown,
by a job of their own, so a request never waits for the write and a crash
loses at most the last minute. A failed write keeps the counts for the next
flush. Counts of the current minute appear after the next flush.

A count of an event inside a transaction is taken after the commit; a rolled
back change counts nothing. A day is the Moscow date when the event is counted,
so an event just before midnight that commits after it counts on the next day.

## What is counted

| `metric` | `dim1` | `dim2` | Counted in |
|---|---|---|---|
| `pairing` | `CREATED`, `OPENED`, `APPROVED`, `CLAIMED`, `EXPIRED` | client: `WEB`, `AGENT`, `MCP`, `APP` | the connections pairing (`internal/feature/connections/pairing.go`) and its expiry job, `CONNECT` pairings only |
| `push` | the FCM `type` | `SENT`, `FAILED`, `TOKEN_GONE`, `NO_DEVICE` | the push module's send (`internal/feature/push/service.go`) |
| `myitmo` | the gateway operation: `sportTimeSlots`, `sportFilters`, `sportSchedule`, `sportSignLimits`, `personality` | `OK` or a failure kind: `AUTH`, `HTTP`, `NETWORK`, `MAPPING` | the My ITMO gateway (`internal/feature/credentials/gateway.go`) |
| `friends` | `REQUESTED`, `ACCEPTED`, `REJECTED`, `CANCELLED`, `REMOVED` | empty | `internal/feature/social/service.go` |
| `sport_attempt` | queue: `AUTO`, `FREE` | executor: `PUSH`, `AGENT` | `recordReservation` (`internal/feature/sport/queue/attempts.go`) |
| `sport_attempt_report` | queue: `AUTO`, `FREE` | outcome: `BOOKED`, `REJECTED`, `FULL`, `FAILED`, `SKIPPED` | `report` (`internal/feature/sport/queue/attempts.go`) |
| `sport_attempt_reported` | queue: `AUTO`, `FREE` | empty | `report` (`internal/feature/sport/queue/attempts.go`) |
| `sport_attempt_priority` | sent priority (`originalPriority`): `HIGH`, `NORMAL`, `UNKNOWN` | arrived priority (`priority`): the same | `report` (`internal/feature/sport/queue/attempts.go`) |
| `http` | route group | status class: `2xx`, `3xx`, `4xx`, `5xx` | `metrics.HTTPRecorder` through `httpx.Count` |
| `http_ms` | route group | latency bucket, the upper bound in ms: `10`, `25`, `50`, `100`, `250`, `500`, `1000`, `2500`, `5000`, `inf` | `metrics.HTTPRecorder` through `httpx.Count` |

- **`pairing`**: a step counts once per pairing: opening a code again, a
  repeated approval or a failed claim does not count. `EXPIRED` is a pending
  code past its lifetime, counted by the job that expires it. Renewals of a
  connection are not counted.
- **`push`**: per device: `SENT` means FCM accepted the message (FCM reports
  no delivery to the device), `FAILED` any other error, `TOKEN_GONE` the
  answer `UNREGISTERED`, after which the registration is removed. `NO_DEVICE`
  counts once for a user without a registered device. Without a Firebase key
  (local development) a message is logged instead of sent and still counts as
  `SENT`.
- **`myitmo`**: every call of the technical credential, by its result. A call
  that throws instead (a failed credential write, a bug) is not counted.
- **`sport_attempt`**: every reserved attempt, counted after the reservation
  commits, by who executes it ([attempt reports](sport-automation.md#attempt-reports)).
- **`sport_attempt_report`**: every stored device report; a repeat that is not
  stored counts nothing. Two devices reporting one attempt count twice.
- **`sport_attempt_reported`**: the first stored report of an attempt, so
  `sport_attempt` `PUSH` minus it is the number of push attempts no device
  reported. A report comes in after its reservation, so an attempt reserved
  just before midnight and reported after it counts on two days.
- **`sport_attempt_priority`**: every stored report that names both FCM
  priorities (Android); `HIGH` / `NORMAL` is a high-priority push FCM
  downgraded. A report missing either (iOS, older apps) is not counted here.
- **`friends`**: only a change that happened: a repeated request or the removal
  of a friendship that is not there counts nothing. `ACCEPTED` includes a
  crossed request. Deleting an account removes its friendships without a count.
- **`http`**: every answer under `/api/`, including the 401 and 403 of the
  security chain and the 413 of the body limit: the counter runs before every
  other middleware but the probes, whose `/api/health` and `/api/ready`
  answers are not counted. A panic that leaves the chain counts as `5xx`. The agent
  long-poll (`/api/client/events`, the only asynchronous route) counts once,
  with the status of its answer.
- **`http_ms`**: the same answers but the asynchronous ones: the long-poll
  waits by design. An answer falls into the first bucket whose bound it does
  not exceed.

The **route group** is the first segment after `/api/` of the route pattern
that matched (`/api/users/{isu}` is `users`), never of the raw path. A request
the security chain answered before it reached a handler gets the route the
router would have matched. No matching route, another method than the
route's, or a pattern whose first segment is not a literal is `other`.

Median and p95 are read from the `http_ms` buckets the way Prometheus'
`histogram_quantile` does: linear interpolation inside the bucket that holds
the rank, the first bucket starting at 0, and a rank in `inf` reading as 5000.
So a value is as precise as its bucket is wide.

## What is never stored

No user, ISU, instance or connection id, IP address, token, user agent,
request path or body, FCM token or message content. The labels are values from
code: enum names, route groups and FCM types; a label outside 1-64 characters
of `[A-Za-z0-9._-]` (`dim2` may be empty) is dropped with a warning that does
not repeat it. The table is not personal data: account deletion does not touch
it.

## Retention

Kept indefinitely; it grows by a few hundred rows a day.

## Adding a counter

The code that owns an event declares its metric once, as a package variable
`metrics.MustDailyMetric("<name>")` next to its labels (the connections
`pairingStepMetric`, push `Metric`, credentials `myItmoMetric`, social
`Metric`, the sport queue `metricAttempt`, `metricReport`, `metricFirstReport`
and `metricAttemptPriority`, `metrics.HTTP` and `metrics.HTTPMillis`), takes its
`DailyCounter` from `DailyCounters.Counter(metric)` when it is constructed and
increments it where the event happens. A name is 1-32 characters of
`[a-z0-9_]` starting with a letter; a second declaration of the same name
panics at startup, so two owners cannot share or collide on a name. Readers
pass the same variable to `DailyCounterReader`. Platform code
(`internal/platform/metrics`) knows no feature. A new metric or label is
documented here.

## Admin

The admin statistics read them through `DailyCounterReader` (sums by day and
`dim2`, by `dim1` and `dim2`, and the first day with any counter), each owner
through its own statistics service, and show them in two routes
([admin API](admin.md#statistics)):

| Counters | Read by | Shown in |
|---|---|---|
| `pairing` | the connections `Stats` (`internal/feature/connections/stats.go`) | `GET /api/admin/stats/features`, `pairing` |
| `push` | the push `Stats` (`internal/feature/push/admin.go`) | `GET /api/admin/stats/server`, `push` and `days[].push*` |
| `myitmo` | the credentials `MyItmoStats` (`internal/feature/credentials`) | `GET /api/admin/stats/server`, `myItmo` and `days[].myItmo*` |
| `http`, `http_ms` | `metrics.HTTPStatistics` (`internal/platform/metrics`, with `LatencyMillis`) | `GET /api/admin/stats/server`, `routes` and `days[]` |

The first day with any counter is `collectedSince` of the server route. The
`friends` and `sport_attempt*` counters are collected but not shown yet.

## Public total

`GET /api/app/stats` -> `ApiResponse<AppStats {users: long}>`, without a
credential: the accounts now, as `users` of the admin statistics (the
placeholder of deleted accounts is none). An account is a person who turned on
the connection to ITMO.Widgets, so people who use the app without it are not in
the number. It holds no other figure and nothing of a person. The value is kept
in memory for 10 minutes; a failed count is not. The site shows it on the first
screen.
