# Go rewrite: background work, in-process state, integrations

Inventory for the Kotlin -> Go port, written against branch `go-rewrite-prep`. Target deployment: exactly one
active backend at a time, a warm standby that may take over at any moment, PostgreSQL with replicas and automatic
failover, features switchable on and off, swappable providers.

Path prefix `K/` = `src/main/kotlin/dev/alllexey/itmowidgets/backend/`. `props:N` = line N of
`src/main/resources/application.properties`. Line numbers point at the annotation or declaration. Both are paths
of the tag `v1.23.1`, the last Kotlin release: the tree holds no Kotlin since the port.

Facts that apply to everything below:

- Scheduling is plain `@EnableScheduling` (`K/Application.kt:20`) with Spring's default scheduler: **one thread**
  for every `@Scheduled` method (no `spring.task.scheduling.*` property). A slow job delays all others; the long
  runs (reviews sync, AI summaries, ISU, sheet rules) are handed to their own single-thread executors for that reason.
- No `@Async`, no coroutine scopes (`runBlocking` only in `MyItmoApiGateway`), no `@EventListener`. One
  `@TransactionalEventListener`, one `@Retryable`.
- The `Clock` bean is `Europe/Moscow` (`K/platform/config/Config.kt:14`); every cron uses `zone = "Europe/Moscow"`.
- The code states "single instance by design" in several places (`K/feature/sport/service/SportUpdateService.kt:28-33`,
  compose `stacks/itmowidgets/compose.yaml` comment on `backend`). Only three jobs have a DB lease, and all three
  drop it unconditionally at startup.

## 1. Background jobs

"2x concurrent" = two processes run it at the same time (split brain during failover). "2x in a row" = it runs
again right after (restart, failover, catch-up).

| # | Job (file:line) | Schedule | What it does | DB tables | External calls | 2x concurrent | 2x in a row | Lease / lock |
|---|---|---|---|---|---|---|---|---|
| J1 | `SportUpdateService.checkOtherUpdates` `K/feature/sport/service/SportUpdateService.kt:66` | cron `0 0 * * * *` MSK, also at startup (`:53`) | Refresh sport dictionaries (time slots, buildings, sections, teachers) | `sport_time_slots`, `sport_buildings`, `sport_sections`, `sport_teachers` | My ITMO `getSportTimeSlots`, `getSportFilters` | Harmless (upserts), wasted My ITMO calls | Harmless | None |
| J2 | `SportUpdateService.checkLessonUpdates` `:72` | cron `0 */10 * * * *` MSK, also at startup (`:55`) | Fetch 21 days of lessons, apply catalog snapshot, then section occurrences (`SportSectionService.pendingSteps/process`), then reconcile unresolved auto forecasts (may reserve attempts and send pushes / agent events) | `sport_lessons`, dictionaries, `sport_update_logs`, `sport_update_logs_new_lessons`, `sport_slot_subscriptions`, `sport_slot_occurrences`, `sport_auto_sign_entries`, `sport_free_sign_entries`, `sport_bookings`, `users` (row lock), `push_devices`, `connections`, `connection_users`, `connection_events`, `sport_attempts`, `service_credentials`, `stats_daily` (via counters) | My ITMO `getSportSchedule`; FCM; agent event log | **Harmful**: forecast reconciliation in both processes can reserve up to `available-1` attempts each, so more users are pushed than places exist (attempts burned). Duplicate `sport_update_logs`. Section occurrences are safe (unique `(subscription_id, starts_at)`) | Safe: 15 min debounce per entry under owner lock (`SportQueueTransitionService.kt:177-178,199`) | None. Per-owner `SELECT ... FOR UPDATE` on `users` |
| J3 | `SportUpdateService.processSportLimits` `:108` | cron `30 * * * * *` MSK (every minute at :30) | Fetch free places; store `places_limit`; reconcile forecasts; then **alternately** notify bound auto entries or free-queue entries (phase flag `:51`) | `sport_lessons.places_limit` + all queue tables of J2 | My ITMO `getSportSignLimits`; FCM; agent event log | **Harmful**, same as J2: each process spends `available` slots on different entries; the per-process phase flag lets both passes run in the same minute | Safe (debounce, attempt counter, `uq_sport_attempts`) | None |
| J4 | `SportUpdateService.cleanupExpiredFreeSignEntries` `:121` | cron `0 0 * * * *` MSK | Expire free entries past deadline | `sport_free_sign_entries`, `users` lock | None | Harmless (owner lock, status recheck) | Harmless | Owner row lock |
| J5 | `SportUpdateService.cleanupExpiredAutoSignEntries` `:128` | cron `0 0 * * * *` MSK | Expire auto entries past predicted end | `sport_auto_sign_entries`, `users` lock | None | Harmless | Harmless | Owner row lock |
| J6 | `TechnicalLogRetentionService.cleanupSportUpdateLogs` `K/feature/sport/service/TechnicalLogRetentionService.kt:22` | cron `0 15 4 * * *` MSK | Delete `sport_update_logs` older than 90 d, batches of 1000, max 100 batches | `sport_update_logs` (+ cascade `sport_update_logs_new_lessons`) | None | Harmless (idempotent deletes, row contention) | Harmless | None |
| J7 | `TechnicalLogRetentionService.cleanupSportAttempts` `:40` | cron `0 25 4 * * *` MSK | Delete `sport_attempts` older than 30 d | `sport_attempts` (+ cascade `sport_attempt_reports`) | None | Harmless | Harmless | None |
| J8 | `PairingService.expireChallenges` `K/feature/connections/service/PairingService.kt:397` | cron `15 * * * * *` MSK (every minute) | Expire pending pairing codes, drop bundles after claim grace, delete challenges > 1 d, delete expired client assertions | `connection_pair_challenges`, `connection_client_assertions`, `stats_daily` | None | Harmless (updates return affected rows, counted once) | Harmless | None |
| J9 | `ConnectionRetention.scheduled` `K/feature/connections/service/ConnectionRetention.kt:30` | cron `0 25 * * * *` MSK | Delete expired/surplus agent events (keep 1000/user, 7 d), revoke unclaimed (15 min) and idle web connections, forget ended ITMO sessions, delete revoked > 90 d | `connection_events`, `connections` | None | Harmless (documented idempotent, `:18`) | Harmless | None |
| J10 | `ConnectionClientRegistry.refresh` `K/feature/connections/service/ConnectionClientRegistry.kt:55` | fixedDelay 60 s, initial 60 s | Reload the client registry into memory | `connection_clients`, `connection_client_grants`, `connection_client_keys` (read) | None | Harmless (local cache) | Harmless | None |
| J11 | `ModerationNoticeService.tick` `K/feature/moderation/service/ModerationNoticeService.kt:39` | fixedDelay 60 s, initial 60 s | Claim due notices (sets `sent_at`), push each (if < 3 d old), purge > 30 d | `moderation_notices` + target views (`subject_links`, `teacher_reviews`, ...), `push_devices` | FCM; My ITMO `getPersonality` (teacher names via `TeacherDisplayNames`) | Safe: `FOR UPDATE SKIP LOCKED` (`K/feature/moderation/persistence/ModerationNoticeRepository.kt:19`) | Safe: `sent_at` committed before push (at most once) | Row locks, SKIP LOCKED |
| J12 | `ClientActivityService.nightly` `K/feature/clients/service/ClientActivityService.kt:75` | cron `0 20 0 * * *` MSK | Write yesterday's client totals, delete installs unseen 180 d | `client_installs`, `stats_clients_daily` | None | Harmless (upsert `DO UPDATE`, last writer wins) | Rerun later in the day overwrites with different windows | None |
| J13 | `PeopleDailyJob.nightly` `K/feature/activity/service/PeopleDailyJob.kt:19` | cron `0 20 0 * * *` MSK | Insert yesterday's active-people row | `stats_people_daily`; reads `client_installs`, `push_devices`, `connections` | None | Harmless (`ON CONFLICT DO NOTHING`) | Harmless | None |
| J14 | `ItmoClientPolicy.logCounts` `K/platform/security/ItmoClientPolicy.kt:41` | cron `0 0 * * * *` MSK | Log and reset in-memory `azp` counts | None | None | Harmless | Harmless | None |
| J15 | `DailyCounterFlusher` `K/platform/metrics/DailyCounterFlusher.kt:23-26` | own thread, fixed delay 60 s; final flush on shutdown (`:39-44`) | Move in-memory counters into `stats_daily` (additive upsert) | `stats_daily` | None | Harmless (each process flushes only its own counts) | Harmless | None |
| J16 | `ReviewsSyncService.scheduledRun` `K/feature/reviews/service/ReviewsSyncService.kt:38` | cron `0 0 5 * * *` MSK; admin `startManual` (`:53`); runs on `reviewsSyncExecutor` | Copy teacher reviews from reviews.work.gd (ETag, 1.5 s between teachers) | `external_review_sync_state`, `external_teacher_reviews`, `admin_audit` | Reviews API `/registry`, `/teacher/{id}` | Mostly harmless (lease prevents), but startup `release()` (`:34-36`) can break a live lease | Harmless (ETag; snapshot apply) | DB lease `external_review_sync_state.running_since`, stale 6 h (`ReviewsSyncStore.kt:151`); no owner id, release is unconditional |
| J17 | `TeacherSummaryService.scheduledRun` `K/feature/reviews/service/TeacherSummaryService.kt:66` | cron `0 30 5 * * *` MSK; admin `startManual` (`:82`), `requestTeacher` (`:91`); runs on `aiSummaryExecutor` | Plan inputs, call Gemini per changed teacher within the daily budget (10 s apart) | `teacher_summary_state`, `teacher_summaries`, reads `teacher_reviews`, `teacher_review_revisions`, `external_teacher_reviews`; `service_credentials` | Gemini `generateContent` via `gemini-proxy` | **Costly**: two runs would both call Gemini (same teacher possibly twice); budget is atomic in DB so total stays capped | Harmless (only changed inputs are generated) | DB lease `teacher_summary_state.running_since`, stale 6 h (`TeacherSummaryStore.kt:108`); unconditional release at startup (`:61-62`) |
| J18 | `IsuVerificationService.scheduledKick` `K/feature/reviews/service/IsuVerificationService.kt:68` | fixedDelay 300 s, initial 60 s; also kick at startup (`:54-57`), after review/link submit (`TeacherReviewService.kt:427`, `SubjectLinkService.kt:366`), from `FlowReaders` (`K/feature/links/service/FlowReaders.kt:88`), after ISU cookie replace (`:80-91`); runs on `isuExecutor` | Log in to ISU, verify reviews (taught-the-author), auto-approve small-flow FLOW links, fetch member lists readers wait for | `teacher_reviews`, `teacher_review_flows`, `schedule_lessons`, `schedule_flows`, `subject_link_revisions`, `isu_flows`, `isu_flow_members`, `isu_flow_teachers`, `sport_lessons`, `service_credentials`, moderation tables (approve/hold) | ISU APEX pages; id.itmo.ru (Keycloak login) | **Harmful-ish**: two ISU sessions, double request rate, race on `KEYCLOAK_IDENTITY` rotation (last writer wins, may store a dead cookie) | Harmless (queue rows updated conditionally on `due_at`) | None in DB; only the 1-thread, 0-queue executor (`IsuExecutorConfig.kt:11-16`) |
| J19 | `IsuVerificationService.maintenance` `:71` | cron `0 40 4 * * *` MSK, on `isuExecutor` | Purge flow caches (members 1 d, teachers 30 d); log in if cookie not renewed for 7 d (keep-alive) | `isu_flows`, `isu_flow_members`, `isu_flow_teachers`, `service_credentials` | ISU login | Cookie rotation race as J18 | Harmless | None |
| J20 | `SheetRuleJob.tick` `K/feature/sheets/service/SheetRuleJob.kt:42` | fixedDelay 60 s, initial 60 s; `kick()` after a user request (`SheetRuleService.kt:45`); runs on `sheetRuleExecutor` | For each pending sheet: check still shared, `fingerprint`, maybe `analyze` within daily budget | `sheet_rules`, `sheet_rule_state`, `subject_link_revisions` (read) | sheet-analyzer unix socket (-> Google Sheets, Codex CLI) | Lease prevents; but startup `recover()` (`:37-39`, `SheetRuleStore.kt` recover) releases the lease and resets RUNNING rows of a live run | Harmless | DB lease `sheet_rule_state.running_since`, stale 30 min, renewed per sheet (`SheetRuleStore.kt:96`); unconditional release |

Startup hooks (run on every start, i.e. on every failover):

| Hook | Event | Does |
|---|---|---|
| `MyItmoService.onApplicationEvent` `K/feature/credentials/service/MyItmoService.kt:31` | `ContextRefreshedEvent`, `@Order(1)` | Seed `MY_ITMO_REFRESH_TOKEN` row from env if empty; build `MyItmoClient` |
| `SportUpdateService.onApplicationEvent` `K/feature/sport/service/SportUpdateService.kt:53` | `ContextRefreshedEvent`, `@Order(2)` | Runs J1 and J2 synchronously (network + pushes during startup) |
| `ReviewsSyncService.onApplicationEvent` `K/feature/reviews/service/ReviewsSyncService.kt:34` | `ApplicationReadyEvent` | `store.release()`: clears the reviews lease |
| `TeacherSummaryService.onApplicationEvent` `K/feature/reviews/service/TeacherSummaryService.kt:61` | `ApplicationReadyEvent` | Clears the summaries lease; seeds `GEMINI_API_KEY` row from env |
| `IsuVerificationService.onApplicationEvent` `K/feature/reviews/service/IsuVerificationService.kt:54` | `ApplicationReadyEvent` | Seeds `ISU_KEYCLOAK_IDENTITY` row from env; kicks J18 |
| `SheetRuleJob.onApplicationEvent` `K/feature/sheets/service/SheetRuleJob.kt:37` | `ApplicationReadyEvent` | Clears the sheet lease, turns `RUNNING` rows back to `PENDING` |
| `DailyCounterFlusher.start` `K/platform/metrics/DailyCounterFlusher.kt:23` | `@PostConstruct` | Starts the flush thread |
| `ItmoJwtVerifier.init` `K/platform/security/ItmoJwtVerifier.kt:30` | `@PostConstruct` | Builds the JWKS provider (cache 10 keys, 7 d) |
| Flyway | Spring Boot | Migrates the schema (`props:15-21`) |

## 2. Event-driven and async work

Executors (all `ThreadPoolTaskExecutor`, in-process, lost on crash):

| Executor | Def | Pool / queue | Used by | On saturation | Lost on crash |
|---|---|---|---|---|---|
| `reviewsSyncExecutor` | `K/feature/reviews/service/ReviewsSyncExecutorConfig.kt:11` | 1 / 0 | J16 | `TaskRejectedException` -> release lease, "already running" | The run; lease stays until startup release or 6 h |
| `aiSummaryExecutor` | `K/feature/reviews/service/AiSummaryExecutorConfig.kt:11` | 1 / 0 | J17 | Same | Same |
| `isuExecutor` | `K/feature/reviews/service/IsuExecutorConfig.kt:11` | 1 / 0 | J18, J19 | Kick dropped (run rereads queue) | Nothing durable (queues are DB due-times) |
| `sheetRuleExecutor` | `K/feature/sheets/service/SheetRuleExecutorConfig.kt:11` | 1 / 0 | J20 | Release lease | Run; lease until startup / 30 min |
| `friendshipNotificationExecutor` | `K/feature/social/service/FriendshipNotificationConfig.kt:10` | 1-2 / 256, abort policy | `UserProfileService.act` after commit (`K/feature/users/service/UserProfileService.kt:85-96`) -> `FriendshipNotificationService.deliver` | Push silently dropped (logged) | **Queued friendship pushes** |
| `daily-counters` scheduled thread | `K/platform/metrics/DailyCounterFlusher.kt:19` | 1 | J15 | n/a | Up to 60 s of counts |
| `client-poll-` `ThreadPoolTaskScheduler` (not a bean) | `K/feature/connections/service/ClientEventSignals.kt:20-25` | 2 | Long-poll completion | n/a | Parked polls (agents re-poll) |

Listeners and after-commit hooks:

| Trigger | Where | Effect |
|---|---|---|
| `@TransactionalEventListener(AFTER_COMMIT)` on `ServiceCredentialReplaced` | `K/feature/reviews/service/IsuVerificationService.kt:80`; published by `ServiceCredentialStore.replace` `K/feature/credentials/service/ServiceCredentialStore.kt:137` | New ISU cookie: drop session, reschedule all pending reviews and link checks, kick J18 |
| After-commit `signals.wake(userId)` | `K/feature/connections/service/ClientEventService.kt:43-47` | Wakes long-polls of that user on this process only |
| After-commit `reload()` | `K/feature/connections/service/ConnectionClientRegistry.kt:87-91` | Registry cache refresh on the writing process |
| After-commit counter increment | `K/platform/metrics/DailyCounters.kt:50-58` | Counts only committed events |
| After-commit friendship enqueue | `K/feature/users/service/UserProfileService.kt:85` | See executor table |
| Post-commit sport delivery | `SportNotificationDeliveryService.deliver` `K/feature/sport/service/SportNotificationDeliveryService.kt:27` | Recheck reservation in a read tx, then FCM or agent event (no tx open) |
| Post-commit agent-booked push | `SportAgentBookedNotificationService.notify` `K/feature/sport/service/SportAgentBookedNotificationService.kt:30`, from `SportAutoSignController`/`SportFreeSignController` mark-satisfied | Push "agent booked" only when an entry was actually satisfied |
| Post-claim connection push | `ConnectionNotificationService.notifyConnected` `K/feature/connections/service/ConnectionNotificationService.kt:20`, from `PairingController.kt:42` | Push "new device connected" (12 h lifetime) |

Retries:

| Where | What |
|---|---|
| `@Retryable` `K/feature/users/service/GroupService.kt:31` (`@EnableRetry` `K/platform/config/Config.kt:10`) | `groupIdsByIdToken`: any exception, 5 attempts, 50 ms backoff, each attempt a `REQUIRES_NEW` tx (dictionary upsert races on concurrent sign-in) |
| ISU `request()` `IsuVerificationService.kt` (lost session) | One re-login and one retry; failed task backoff 30 min doubling up to 24 h (`FAILURE_DELAY`, `MAX_BACKOFF`); no cookie / expired: all due tasks wait 6 h |
| My ITMO library | On 401: one forced token refresh and one retry (`MyItmoApi` `MyItmoAuth.kt:33-45`) |
| Gemini | None in a run: a failure stops the run; per-teacher attempts capped by `maxAttempts=3` across runs |
| Sheet analyzer | None in a run; per-sheet attempts capped at 3; busy/unavailable defers without an attempt |
| Sport attempts | Up to 10 attempts per entry, 15 min apart (`SportQueueTransitionService.kt:177,199`) |
| FCM | No app-level retry; Firebase Admin SDK defaults only |
| `DailyCounterFlusher` | Failed write restores counts for the next flush |

Startup recovery: see the startup hooks table. Recovery today = "clear every lease and resume", which is only
correct when no other process can be running.

## 3. In-process state

| Holder (file:line) | Keeps | Lost on restart / failover | Impact | Go recommendation |
|---|---|---|---|---|
| `SportUpdateService.processAutoSignNext` `K/feature/sport/service/SportUpdateService.kt:51` | Alternation phase auto/free | Phase restarts at "free" | Minor fairness skew | Stateless: derive from the tick (minute number parity) or persist one row |
| `SportCatalogService.reportedReasons`, `normalizedLessons` `K/feature/sport/service/SportCatalogService.kt:44-45` | Log dedup sets | Logs repeat once | None | Keep in memory |
| `WindowLimiter` instances `K/platform/ratelimit/WindowLimiter.kt:14`: `PairingService.kt:94-97` (renew 10/h, claim 1/s, open 30/10 min, decide 20/h), `ConnectionAuthService.kt:30-31` (events 120/min, routes 60/min), `SheetRuleService.kt:34` (user analyses/h) | Fixed-window counters | Counters reset | Short burst allowance after failover | Keep in memory (single active); move to DB only if ever active-active |
| `ClientEventSignals.waiting` `K/feature/connections/service/ClientEventSignals.kt:38` | Parked agent long-polls | Polls dropped | Agents reconnect; no data loss (events in DB) | Keep in memory; optional `LISTEN/NOTIFY` |
| `ConnectionClientRegistry.cache` `K/feature/connections/service/ConnectionClientRegistry.kt:37` | Client registry | Reloaded on first use | None | Rebuild at startup + periodic reload |
| `ClientActivityService.recent` `K/feature/clients/service/ClientActivityService.kt:27` | Last header per install (write throttle 1 h) | One extra write per active client | None | Keep in memory |
| `ClientVersionService.recent` `K/feature/push/service/ClientVersionService.kt:22` | Last build per user (write throttle) | One extra write per user | None | Keep in memory |
| `ActiveWeekRecorder.current` `K/feature/activity/service/ActiveWeekRecorder.kt:19` | Users recorded this week | Reloaded from `stats_user_active_weeks` | None | Rebuild lazily from DB (as now) |
| `DailyCounters.pending` `K/platform/metrics/DailyCounters.kt:25` | Unflushed stats counts | Up to 60 s of counts on crash | Small stats gap | Keep; flush every minute and on SIGTERM |
| `ItmoClientPolicy.counts` `K/platform/security/ItmoClientPolicy.kt:26` | Hourly `azp` counts for a log line | One hour of log counts | None | Keep in memory |
| `FlowReaders.wanted`, `requests` `K/feature/links/service/FlowReaders.kt:36-37` | Flows waiting for an ISU member fetch; futures readers wait on (5 s) | Queue dropped | Reader gets "not a member" until next read after 30 min retry window resets; next read re-queues | Keep in memory; optionally queue in DB (`isu_flows.members_requested_at`) |
| `TeacherNamesService.cache`, `sourceRetryAt` `K/feature/reviews/service/TeacherNamesService.kt:16-21` | Official teacher names from My ITMO (12 h, 4096 LRU), outage backoff | Re-fetched | Extra My ITMO calls | Keep in memory (names must not be stored, by design) |
| `IsuVerificationService.session` `K/feature/reviews/service/IsuVerificationService.kt:52` + `IsuSession` cookie jar `K/feature/reviews/service/IsuClient.kt:43-54,79` | Live ISU APEX session | New login (rotates `KEYCLOAK_IDENTITY`) | One extra ISU login | Keep in memory; the cookie itself is already in `service_credentials` |
| `HttpIsuClient.lastRequestAt` `K/feature/reviews/service/IsuClient.kt:75,200` | 2 s pacing | Pace restarts | None | Keep in memory |
| `ModerationSettingsService.cache` `K/feature/moderation/service/ModerationSettingsService.kt:31` | Policy per target, 30 s TTL | Reloaded | None | Keep in memory (TTL) |
| `MyItmoService.myItmo` (`TokenManager` mutex, `MyItmoApi`) `K/feature/credentials/service/MyItmoService.kt:29` | Refresh serialization | Tokens read from `service_credentials` | None in single-active; concurrent refresh from two processes is tolerated by the library (re-reads storage on rejection; a refresh does not revoke the old refresh token) | Keep a process mutex; add a DB row lock around refresh if two processes may overlap |
| `ItmoJwtVerifier.jwkProvider` `K/platform/security/ItmoJwtVerifier.kt:32-34` | id.itmo.ru JWKS cache (10 keys, 7 d) | Refetched on demand | First requests fetch JWKS | Rebuild at startup / on demand |
| Executor queues (section 2) | In-flight runs, friendship pushes | Lost | Friendship pushes lost; runs resume via DB queues | Durable where it matters (see 5, 7) |
| `PairingService.random`, identity key (`IdentityTokens`) | SecureRandom, parsed Ed25519 key from env | Re-parsed | None | Load at startup from config |

## 4. External integrations

| System | How called | Auth / credentials | Timeouts, retries, pacing | Real-world side effects |
|---|---|---|---|---|
| My ITMO (`https://my.itmo.ru`) via `dev.alllexey:my-itmo-api:2.5.1` (`gradle/libs.versions.toml:10`) | `MyItmoApiGateway` `K/feature/credentials/service/MyItmoApiGateway.kt:33`, `runBlocking` bridge `:82-104`; Ktor OkHttp engine from `defaultEngine()` (`MyItmoEngineConfig.kt:12`: no cookies, cache, redirects) | Technical account tokens in `service_credentials` rows `MY_ITMO_REFRESH_TOKEN`, `MY_ITMO_ACCESS_TOKEN`, `MY_ITMO_ID_TOKEN`; env `MY_ITMO_REFRESH_TOKEN` only seeds an empty row (`MyItmoService.kt:32`); rotation written by `ServiceCredentialStore.rotateMyItmo` (`:78`) | Sport calls: no app deadline (`Duration.INFINITE`, `:67`), OkHttp defaults 10 s connect/read/write; `personality`: 3 s deadline (`:154`); 401 -> one refresh + retry (library); auth failure marks credential FAILED (`SportUpdateService.kt:89-95`) | Read only. Backend never books, signs up or cancels: devices and agents do |
| id.itmo.ru | (a) JWKS for user bearer tokens `ItmoJwtVerifier` (`props:27-28`); (b) token refresh endpoint inside My ITMO library; (c) Keycloak login for ISU (`IsuConfig.identityUrl`, cookie `KEYCLOAK_IDENTITY`) | (a) none; (b) refresh token above; (c) `ISU_KEYCLOAK_IDENTITY` row | JWKS cached 7 d; ISU 10 s connect / 30 s request | (c) rotates the ISU cookie; stored via `recordRenewal` |
| ISU (`https://isu.ifmo.ru/pls/apex/`) | `HttpIsuClient` `K/feature/reviews/service/IsuClient.kt:73`: `login` `:77`, `members` `:110`, `teachers` `:146`; HTML scraping (APEX reports), browser UA | `service_credentials.ISU_KEYCLOAK_IDENTITY`; env `ISU_KEYCLOAK_IDENTITY` seeds only | 10 s connect, 30 s request, 2 s between requests, max 10 manual redirects, 20 member pages, 5 MiB body; backoff in section 2 | None in ISU. Locally: auto-approves FLOW links, marks reviews verified |
| Firebase Cloud Messaging | `FcmService.send` `K/feature/push/service/FcmService.kt:55`, `DeviceService.sendDataMessageToUser` `K/feature/push/service/DeviceService.kt:147`; message built in `PushMessageFactory.kt` (Android HIGH priority + TTL to deadline `:45`; APNs alert, `apns-collapse-id`, `apns-expiration` `:81-82`) | Service-account JSON file at `FIREBASE_KEY_PATH` (`props:26`, `FirebaseConfig.kt:16-24`); blank path -> no Firebase, pushes only logged | SDK defaults; no app retry; `UNREGISTERED` deletes the device if token still matches | **Pushes to users**. A sport push makes the device try to book a place in My ITMO |
| Gemini API | `HttpGeminiClient` `K/feature/reviews/service/GeminiClient.kt:60`, `POST {base}/v1beta/models/{model}:generateContent` (`:99`), only via HTTP proxy `gemini-proxy:3128` (`:69`) | `service_credentials.GEMINI_API_KEY` (header `x-goog-api-key` `:79`); env `GEMINI_API_KEY` seeds only | 10 s connect, 90 s request, 1 MiB body, 10 s between requests, daily budget in `teacher_summary_state` (LA day) | Paid API usage |
| Reviews project (`https://reviews.work.gd`) | `HttpReviewsApiClient` `K/feature/reviews/service/ReviewsApiClient.kt:73`: `GET /registry` (`If-None-Match`) `:85,145`, `GET /teacher/{id}` `:111` | None | 10 s connect, 30 s request, 5 MiB body, 1.5 s between teachers, follows redirects | None |
| Google Sheets | Not called by Backend. Only via sheet-analyzer (XLSX export + `htmlview` of `docs.google.com`, no proxy); Backend only normalizes sheet URLs (`K/feature/links/model/ResourceUrlPolicy.kt:21`) | Public sheets only | Analyzer side | None |
| sheet-analyzer (host service, `sheet-analyzer/README.md`) | `UnixSocketSheetAnalyzerClient` `K/feature/sheets/service/SheetAnalyzerClient.kt:64`: newline JSON `{"version":1,"op":"fingerprint","sheet_id":...}` (or `"op":"analyze"`) over `SHEET_ANALYZER_SOCKET` (compose mounts `/srv/data/sheet-analyzer/run`, group 962) | None (filesystem permissions); analyzer runs `codex exec` with a dedicated Codex login (`SHEET_ANALYZER_PROVIDER=codex`; `claude` is a manual rollback, never an automatic fallback) | fingerprint 120 s, analyze 480 s, response max 256 KiB; analyzer itself: one op of each kind at a time (`busy`), model timeout 420 s | Usage of the owner's Codex subscription with no per-call cap (the Claude rollback keeps `--max-budget-usd 5`); daily budget in `sheet_rule_state` (MSK day), separate per environment while dev and production share the one analyzer |
| Egress proxy (srvscripts `stacks/egress`) | Joins network `gemini` as `gemini-proxy` (compose `networks.gemini`); Backend uses it for Gemini only. The analyzer's Codex CLI uses `http://127.0.0.1:3183` (the Claude rollback `:3181`) | None | n/a | Fixes the egress IP / region for Gemini and the analyzer's model |
| PostgreSQL 17 | Spring JDBC/JPA, `DB_URL` single host `jdbc:postgresql://database:5432/...` | `DB_USER`, `DB_PASSWORD` env | Defaults (Hikari) | n/a |

my-itmo-api surface the backend uses (all imports of `dev.alllexey.itmoapi.*`):

| Library symbol | Used in | Use |
|---|---|---|
| `myitmo.MyItmoClient` (ctor `(MyItmoConfiguration, TokenStorage, HttpClientEngine, kotlin.time.Clock)`; props `.tokens`, `.sport`, `.personalities`) | `MyItmoService.kt:36`, `MyItmoApiGateway.kt:83-93` | Client of the technical account |
| `myitmo.MyItmoConfiguration.DEFAULT` | `MyItmoService.kt:36` | Prod origin `https://my.itmo.ru`, ITMO.ID client `student-personal-cabinet`, issuer `https://id.itmo.ru/auth/realms/itmo`, `Accept-Language: ru`, 30 s clock skew |
| `itmoid.TokenStorage` (`suspend read(): TokenSet?`, `suspend write(TokenSet?)`) | implemented by `MyItmoService.kt:39-56` | Token persistence in `service_credentials` |
| `itmoid.TokenSet(accessToken, accessExpiresAt, refreshToken, refreshExpiresAt, idToken)` | `MyItmoService.kt:44-50`, `ServiceCredentialStore.kt:78` | Snapshot; placeholder `not-issued` + epoch 0 forces a refresh |
| `TokenManager.validAccessToken()` (via `client.tokens`) | `MyItmoApiGateway.kt:89` | Refresh before the call (POST `{issuer}/protocol/openid-connect/token`, `grant_type=refresh_token`) |
| `myitmo.sport.SportApi.getSportTimeSlots()` -> `List<TimeSlot>` (`id`, `timeStart`, `timeEnd`) | `:37` | `GET /api/sport/time_slots` |
| `SportApi.getSportFilters()` -> `SportFilters` (`buildingId`, `sectionId`, `teacherIsu`: `List<core.IdValuePair>` with `id`, `value`) | `:40-46` | `GET /api/sport/sign/schedule/filters` |
| `SportApi.getSportSchedule(dateStart, dateEnd)` (kotlinx `LocalDate`) -> `List<SportSchedule>` (`.lessons: List<SportLesson>?`) | `:48-53` | `GET /api/sport/sign/schedule`; `SportLesson` fields used: `id, date, dateEnd, sectionId, sectionName, sectionLevel, lessonLevel, typeId, buildingId, roomId, roomName, available, timeSlotId, timeSlotStart, timeSlotEnd, teacherIsu, teacherFio` (`:127-145`); epoch 0 = missing date |
| `SportApi.getSportSignLimits()` -> `Map<Long, Map<Long, SportSignLimit>>` (`limit`, `available`) | `:55-58` | `GET /api/sport/sign/schedule/limits`; inner key = lesson id |
| `personalities.PersonalitiesApi.getPersonality(isu: Long)` -> `Personality` (`isu`, `fio`) | `:60-64` | `GET /api/personalities/persons/{isu}` |
| `core.MyItmoException` (`Network`, `Http(status)`, `Auth(status)`, `Api(status, code, message)`, `Empty`, `Decode`) | `:107-121` | Failure mapping to `MyItmoResult` |
| `core.defaultEngine()` | `MyItmoEngineConfig.kt:12` | OkHttp engine, no cookies/cache/redirects |
| `core.IdValuePair` | `:125` | Filter entries |

Not used: sign-up, cancel, personal sport endpoints, schedule, ITMO.ID login/logout. The Go port needs only: token
refresh against ITMO.ID, the 4 sport GETs, the personality GET, the envelope parsing (`error_code`/`code` != 0 is an
API error even on 2xx; 401 -> refresh once and retry).

## 5. Side effects that must never happen twice

| Side effect | Where | What prevents duplicates today | Gap |
|---|---|---|---|
| Sport attempt reservation (spends one of max 10 attempts, triggers a booking try on the device or agent) | `SportQueueTransitionService.prepareAutoNotification/prepareFreeNotification` `K/feature/sport/service/SportQueueTransitionService.kt:41,87` | Owner row lock `users ... FOR UPDATE`; recheck of status, attempts and 15 min debounce under the lock; attempt counter; `uq_sport_attempts (queue, entry_id, attempt)` (`V41__sport_attempts.sql:20`); booking check `uq_user_sport_lesson` / `sport_bookings` | Capacity is per process: two schedulers each spend `available` slots (J2, J3) |
| Sport push (device books in My ITMO) | `SportNotificationDeliveryService.deliver` `:27` | One delivery per committed reservation; recheck `isIntentCurrent` (`SportQueueTransitionService.kt:142`); attempt key `sport-<queue>:<entryId>:<attempt>` (`K/feature/sport/model/SportAttemptKey.kt:8`) in FCM data `attempt`; iOS `apns-collapse-id sport-<entryId>` | No outbox: crash after commit loses the attempt (at most once, documented `docs/contracts/sport-automation.md:246-250`). FCM has no idempotency key |
| Sport agent event (agent books in My ITMO) | `ClientEventService.append` `K/feature/connections/service/ClientEventService.kt:37` | `uq_client_events_dedup (user_id, dedup_key)` (`V25__connections.sql:106`) + `exists` check under `connection_users` row lock; dedup key = attempt key | Agent must treat the event id as idempotency key (at-least-once delivery) |
| Exactly one executor per attempt (agent xor push) | `SportAttemptExecutor` decided at reservation and stored in `sport_attempts.executor` | Stored with the reservation | None |
| Attempt reports | `SportAttemptService.report` `K/feature/sport/service/SportAttemptService.kt:59` | Attempt row `FOR UPDATE`, `uq_sport_attempt_reports (attempt_id, install_id)`, cap 5 | None |
| Auto -> free transfer | `SportAutoSignTransferService.transferEntry` `K/feature/sport/service/SportAutoSignTransferService.kt:24` | Owner lock, status recheck, `uq_free_sign_not_cancelled`, `uq_auto_sign_not_cancelled` | None |
| Section occurrence -> auto entry | `SportSectionService.process` `K/feature/sport/service/SportSectionService.kt:157` | Owner lock, `uq_sport_section_occurrence (subscription_id, starts_at)` | Cap race noted in code (`:88`): one extra subscriber possible |
| Agent-booked push | `SportAgentBookedNotificationService.notify` | Sent only when mark-satisfied changed state | Retry of the call after a timeout cannot double it (state already satisfied) |
| Moderation notice push | J11 | `FOR UPDATE SKIP LOCKED`, `sent_at` set before sending | At most once: lost on crash between commit and FCM |
| Friendship push | `FriendshipNotificationService.deliver` `K/feature/social/service/FriendshipNotificationService.kt:32` | State transition in `FriendService` (`:63`: repeated requests do not notify); agent copy deduped by key `friend:<event>:<actorIsu>:<epoch>` | In-memory queue: lost on crash |
| "New device connected" push | `ConnectionNotificationService` | Claim is single-use (`uq_pair_challenges_pending_code`, claim state) | Lost on crash after claim commit |
| Gemini request (money) | J17 | DB lease; atomic daily budget `takeBudget` before each call; `markAttempt` before call | Startup clears the lease unconditionally: a split-brain second run calls Gemini again |
| Model analysis via analyzer (money) | J20 | DB lease renewed per sheet; atomic daily budget; analyzer `busy` per host | Startup clears lease; two hosts = two analyzers, `busy` does not span hosts |
| ISU login (rotates `KEYCLOAK_IDENTITY`) | J18, J19 | Single-thread executor per process | No DB lock: two processes can race on rotation and store a stale cookie |
| My ITMO refresh (rotates refresh token) | library `TokenManager` | Process mutex; library re-reads storage on rejection; old refresh token stays valid | No cross-process lock |
| Credential replace by admin | `ServiceCredentialStore.replace` `:124` | Row locks, audit row in same tx | None |
| Daily stats rows | J12, J13, J15 | Upserts / `ON CONFLICT` | J12 rerun overwrites values |

## 6. Configuration

All properties from `application.properties` and every `@ConfigurationProperties` class (registered in
`K/Application.kt:21-33`) or `@Value`. "Switch" = effectively turns a feature or provider on/off.

| Property | Env var | Default | Feature | Switch? |
|---|---|---|---|---|
| `spring.application.name` (`props:1`) | - | `ITMO.Widgets-backend` | platform | no |
| `spring.datasource.driver-class-name/url/username/password` (`props:2-5`) | `DB_URL`, `DB_USER`, `DB_PASSWORD` | required | DB | no (single-host URL; failover needs multi-host or a proxy) |
| `spring.jpa.hibernate.ddl-auto` (`props:7`) | - | `validate` | DB | no |
| `spring.jpa.properties.hibernate.jdbc.time_zone` (`props:8`) | - | `UTC` | DB | no |
| `spring.jpa.open-in-view` (`props:10`) | - | `false` | DB | no |
| `logging.level...SqlExceptionHelper` (`props:13`) | - | `OFF` | logging | no |
| `spring.sql.init.mode` (`props:14`) | - | `never` | DB | no |
| `spring.flyway.*` (`props:15-21`) | - | enabled, `classpath:db/migration`, validate, naming check, no baseline, clean disabled | DB migrations | no |
| `server.port` (`props:22`) | - | `8080` | web | no |
| `spring.web.locale` (`props:24`) | - | `ru` | web | no |
| `firebase.key.path` (`props:26`; `FirebaseConfig.kt:16,19`) | `FIREBASE_KEY_PATH` | empty | push | **yes**: blank -> no FCM bean, `FcmService` logs instead of sending |
| `id.itmo.jwks-url` (`props:27`; `ItmoJwtVerifier.kt:22`) | - | `https://id.itmo.ru/.../certs` | auth | no |
| `id.itmo.issuer` (`props:28`; `:25`) | - | `https://id.itmo.ru/auth/realms/itmo` | auth | no |
| `id.itmo.allowed-clients` (`props:31`; `ItmoClientPolicy.kt:19`) | - | `student-personal-cabinet` | auth | no |
| `id.itmo.azp-mode` (`props:32`) | - | `enforce` (`log` = accept all) | auth | yes (enforcement on/off) |
| `itmowidgets.app.version`, `min-version`, `note` (`props:34-36`; `AppConfig.kt:6`) | `APP_VERSION`, `MIN_APP_VERSION`, `APP_VERSION_NOTE` | `2.1`, `2.1`, empty | app version (fallback for `app_settings`) | no |
| `itmowidgets.app.ios.version`, `min-version`, `note` (`props:37-39`) | `IOS_APP_VERSION`, `IOS_MIN_APP_VERSION`, `IOS_APP_VERSION_NOTE` | `2.3`, `2.3`, empty | app version | no |
| `itmowidgets.my-itmo.refresh-token` (`props:41`; `MyItmoConfig.kt:5`) | `MY_ITMO_REFRESH_TOKEN` | empty | sport catalog, names | no (seed only; DB row authoritative) |
| `itmowidgets.connections.agent-enabled` (`props:46`; `ConnectionsConfig.kt:15`) | `AGENT_ENABLED` | `true` | connections / sport agents | **yes** (off: agents 403, attempts go to devices) |
| `itmowidgets.connections.mcp-enabled` (`props:47`) | `MCP_ENABLED` | `true` | connections | **yes** |
| `itmowidgets.connections.liveness` (`props:48`) | - | `3m` | connections | no |
| `itmowidgets.connections.max-per-client` (`props:49`) | - | `5` | connections | no |
| `itmowidgets.connections.web-idle` (`props:50`) | `WEB_CONNECTION_IDLE` | `30d` | connections / web | no |
| `itmowidgets.connections.admin-max-age` (`props:51`) | `WEB_ADMIN_MAX_AGE` | `7d` | web admin | no |
| `itmowidgets.connections.audience` (`props:54`) | - | `https://widgets.alllexey.dev` | connections | no |
| `itmowidgets.connections.identity.private-key` (`props:55`) | `CONNECTIONS_IDENTITY_KEY` | empty | identity grant | **yes** (empty: identity grant unavailable) |
| `itmowidgets.connections.identity.key-id` (`props:56`) | `CONNECTIONS_IDENTITY_KEY_ID` | `identity-1` | identity grant | no |
| `itmowidgets.account.recent-auth` (`props:59`; `@Value` `UserController.kt:34`) | `ACCOUNT_RECENT_AUTH` | `10m` | account deletion | no |
| `itmowidgets.moderation.revert-window` (`props:62`; `ModerationConfig.kt:7`) | - | `10m` | moderation | no |
| `itmowidgets.retention.sport-update-log-days` (`props:66`; `RetentionConfig.kt:5`) | `SPORT_UPDATE_LOG_RETENTION_DAYS` | `90` | J6 | no |
| `itmowidgets.retention.batch-size` (`props:67`) | `TECHNICAL_LOG_RETENTION_BATCH_SIZE` | `1000` | J6, J7 | no |
| `itmowidgets.retention.sport-attempt-days` (`props:68`) | `SPORT_ATTEMPT_RETENTION_DAYS` | `30` | J7 | no |
| `itmowidgets.sport.sections.cap-share` (`props:71`; `SportSectionConfig.kt:11`) | `SPORT_SECTION_CAP_SHARE` | `0.5` | sport sections | no |
| `itmowidgets.sport.sections.queue-order` (`props:73`) | `SPORT_SECTION_QUEUE_ORDER` | `alternating` (`fifo`) | sport queue | strategy switch (bean choice `SportAutoQueueOrder.kt:49-53`) |
| `itmowidgets.client-version.refresh` (`props:76`; `ClientVersionConfig.kt:7`) | - | `1h` | push devices | no |
| `itmowidgets.reviews-sync.enabled` (`props:79`; `ReviewsSyncConfig.kt:7`) | `REVIEWS_SYNC_ENABLED` | `false` | J16 | **yes** |
| `itmowidgets.reviews-sync.base-url` (`props:80`) | `REVIEWS_SYNC_BASE_URL` | `https://reviews.work.gd` | J16 | no |
| `itmowidgets.reviews-sync.request-delay` (`props:81`) | `REVIEWS_SYNC_REQUEST_DELAY` | `1500ms` | J16 | no |
| `itmowidgets.reviews-sync.connect-timeout`, `request-timeout` (`props:82-83`) | - | `10s`, `30s` | J16 | no |
| `itmowidgets.isu.keycloak-identity` (`props:87`; `IsuConfig.kt:12`) | `ISU_KEYCLOAK_IDENTITY` | empty | J18 | no (seed only; no cookie in DB -> queues wait 6 h) |
| `itmowidgets.isu.base-url`, `identity-url` (`props:88-89`) | - | `https://isu.ifmo.ru`, `https://id.itmo.ru/auth/realms/itmo/` | J18 | no |
| `itmowidgets.isu.request-delay`, `connect-timeout`, `request-timeout` (`props:90-92`) | - | `2s`, `10s`, `30s` | J18 | no |
| `itmowidgets.isu.flow-link-max-members` (`props:94`) | - | `50` | FLOW link auto-approval | **yes**: `0` turns ISU approval off |
| `itmowidgets.isu.user-agent` (class only `IsuConfig.kt:20`) | - | Chrome UA | J18 | no |
| `itmowidgets.ai-summary.enabled` (`props:98`; `AiSummaryConfig.kt:13`) | `AI_SUMMARY_ENABLED` | `false` | J17 | **yes** |
| `itmowidgets.ai-summary.api-key` (`props:99`) | `GEMINI_API_KEY` | empty | J17 | no (seed only) |
| `itmowidgets.ai-summary.model` (`props:100`) | `GEMINI_MODEL` | empty (required when enabled) | J17 | provider model |
| `itmowidgets.ai-summary.proxy-host`, `proxy-port` (`props:101-102`) | `GEMINI_PROXY_HOST`, `GEMINI_PROXY_PORT` | empty, `3128` | J17 egress | no |
| `itmowidgets.ai-summary.daily-request-budget` (`props:103`) | `AI_SUMMARY_DAILY_BUDGET` | `0` (must be > 0 when enabled) | J17 | effectively (0 fails startup if enabled) |
| `itmowidgets.ai-summary.request-delay` (`props:104`) | `AI_SUMMARY_REQUEST_DELAY` | `10s` | J17 | no |
| `itmowidgets.ai-summary.thinking-budget` (`props:105`) | `GEMINI_THINKING_BUDGET` | empty (null) | J17 | no |
| `itmowidgets.ai-summary.max-output-tokens` (`props:106`) | `GEMINI_MAX_OUTPUT_TOKENS` | `2048` | J17 | no |
| `itmowidgets.ai-summary.base-url` (`props:107`) | - | `https://generativelanguage.googleapis.com` | J17 | no |
| `itmowidgets.ai-summary.budget-zone` (`props:108`) | - | `America/Los_Angeles` | J17 | no |
| `itmowidgets.ai-summary.connect-timeout`, `request-timeout` (`props:109-110`) | - | `10s`, `90s` | J17 | no |
| `itmowidgets.ai-summary.max-input-reviews`, `max-input-chars`, `max-attempts`, `temperature` (class only `AiSummaryConfig.kt:24-27`) | - | `60`, `60000`, `3`, `0.2` | J17 | no |
| `itmowidgets.sheet-rules.enabled` (`props:113`; `SheetRulesConfig.kt:11`) | `SHEET_RULES_ENABLED` | `false` | J20 | **yes** |
| `itmowidgets.sheet-rules.socket-path` (`props:114`) | `SHEET_ANALYZER_SOCKET` | empty (absolute path required when enabled) | J20 | no |
| `itmowidgets.sheet-rules.model` (`props:115`) | `SHEET_ANALYZER_MODEL` | `claude-sonnet-5-5` (label only, independent of the model the host analyzer runs: `gpt-6.1-terra` since PR #90) | J20 | no |
| `itmowidgets.sheet-rules.daily-budget` (`props:116`) | `SHEET_RULES_DAILY_BUDGET` | `0` (1..10000 when enabled) | J20 | effectively |
| `itmowidgets.sheet-rules.user-requests-per-hour` (`props:117`) | `SHEET_RULES_USER_REQUESTS_PER_HOUR` | `5` | sheet requests | no |
| `itmowidgets.sheet-rules.stale-after` (`props:118`) | `SHEET_RULES_STALE_AFTER` | `1d` | J20 | no |
| `itmowidgets.sheet-rules.max-attempts` (`props:119`) | - | `3` | J20 | no |
| `itmowidgets.sheet-rules.fingerprint-timeout`, `analyze-timeout` (`props:120-121`) | - | `120s`, `480s` | J20 | no |

The Go image reads the same variables and adds `NODE_NAME`, `TRUSTED_PROXIES`, `DB_MAX_CONNS`, `SERVER_PORT` and
`FEATURE_<NAME>_ENABLED`, all with defaults ([multi-node.md](multi-node.md#configuration)).

Runtime switches stored in the DB (not properties): `app_settings` (app version metadata, admin-edited),
`moderation_settings` (premoderation per target), `connection_clients.status` (suspend a client), per-user agent
grant (inert, `ClientAccessService.kt`). Hard-coded constants that look like config: attempt debounce 15 min and max
attempts (`SportQueueTransitionService.kt:199`, `maxNotificationAttempts` per entry), ISU backoffs, all leases, all
rate limits in section 3, event retention 7 d / 1000 per user, notice retention 30 d.

## 7. Go porting notes

Job runner (single active instance):

- The whole scheduler (and the startup hooks that do work: J1/J2 at startup, ISU kick) is gated by the **leader
  lease** in PostgreSQL, not by "I started": the row `job_leader(id, holder, fencing_token, expires_at)` of `V44`,
  renewed every 10 s for 30 s, with a fencing token checked by side-effect writes (`Fence`); no advisory lock, which
  would vanish with the old primary ([multi-node.md](multi-node.md#leader-lease)). How the jobs map onto the
  scheduler is in [Go scheduler](#go-scheduler).
- Replace every "release the lease at startup" (`ReviewsSyncService.kt:34-36`, `TeacherSummaryService.kt:61-62`,
  `SheetRuleJob.kt:37-39`) with expiry-based takeover: leases get a holder id and `expires_at`, are renewed by the
  running process, and are only stolen when expired. Release must be `WHERE holder = me`.
- Per-job leases needed even under a leader (they protect against a stale leader that has not noticed it lost
  leadership): J2, J3 (sport reservations, pushes), J16, J17, J18/J19 (ISU, currently no DB lock at all), J20.
  Optional for the idempotent rest (J4-J15).
- Keep one goroutine per job with "skip if previous still running" semantics (Spring `fixedDelay` and cron on a
  single thread never overlap a job with itself). Do not let a slow J2 block J3 the way the single Spring thread does
  today, but do make J2 and J3 mutually exclusive: both reserve attempts on the same queues.
- Crons are Europe/Moscow wall-clock; J3 runs every minute at second 30, J8 at second 15, J2 every 10 minutes at
  second 0. Fixed delays: J10, J11, J20 tick (60 s), J18 (300 s, first after 60 s).
- On failover, missed cron ticks are not caught up today; everything is designed to resume from DB state. Keep that.
- Every job must tolerate a PostgreSQL failover mid-run: short transactions, retry the tick, never hold a tx across
  HTTP (the Kotlin code already follows this: `Propagation.NOT_SUPPORTED` on job services). `DB_URL` stays one host:
  each Backend talks only to its local database, and after a failover the instance next to the new primary takes
  over ([multi-node.md](multi-node.md#backend)).

Where idempotency is missing or weak:

- Sport capacity budget is per process (J2, J3): under a leader lease this is fine; add a fencing check in the
  reservation transaction (`UPDATE job_leader ... WHERE fencing_token = $me` or compare) so a stale leader cannot
  reserve.
- Sport push / moderation notice / connection push / friendship push are at-most-once with no outbox; a failover
  between commit and FCM loses them. If that matters, add a `push_outbox` table written in the same tx (the attempt
  key is a ready idempotency key; FCM itself has none). Friendship pushes are the weakest (in-memory queue of 256).
- ISU login rotates a shared cookie with no cross-process lock: lock the `service_credentials` row (`FOR UPDATE`)
  around login + `recordRenewal`, and rely on the leader lease for J18.
- My ITMO token refresh: wrap refresh in a `service_credentials` row lock so a standby that briefly overlaps never
  writes an older token set over a newer one.
- Gemini / analyzer runs: keep the atomic DB budgets; add per-teacher / per-sheet claim (`markAttempt` /
  `markRunning` already exist) with holder id so two runs never call the paid API for the same item.
- J12 rerun overwrites stats with different windows; make it `ON CONFLICT DO NOTHING` like J13 if exact first-run
  semantics are wanted.
- Alternation phase (J3) is process memory: derive it from the tick time.

Failover-specific risks:

- The sheet-analyzer is a host process reached over a unix socket and authenticated by a dedicated Codex login on the host:
  a standby on another host needs its own analyzer + Codex login + socket, or J20 must be disabled there.
- `gemini-proxy` / egress is a compose network on this host; the standby needs an equivalent proxy (Gemini region
  restrictions: `LOCATION` errors, `GeminiClient.kt` `FAILED_PRECONDITION`).
- Firebase key file and `CONNECTIONS_IDENTITY_KEY` must be present on the standby (identity tokens signed by a
  different key break clients holding the old JWKS `kid`).
- Flyway runs at every start in Kotlin. In Go only the active instance migrates, on taking the lease, so a standby
  with a newer image never touches the schema ([multi-node.md](multi-node.md#migrations)).
- In-flight agent long-polls and the `FlowReaders` queue are lost; both recover on the next request.

Feature switches and swappable providers:

- Today: per-feature `enabled` booleans (reviews sync, AI summaries, sheet rules, agents, MCP), "empty value =
  off" (Firebase key path, identity key), and one strategy enum (sport queue order). Credentials for providers live
  in `service_credentials` rows keyed by an enum that names the provider (`GEMINI_API_KEY`).
- For Go: one `features` config block, each feature `{enabled, provider, provider settings}`; an interface per
  capability (`Summarizer`, `PushSender`, `SheetAnalyzer`, `ReviewsSource`, `MyItmo`, `IsuSource`) with a
  no-op/log implementation when disabled, chosen at startup. Key credential rows by `(provider, kind)` instead of
  `GEMINI_API_KEY`, and store `model`/`provider` with each generated summary (`teacher_summaries` already stores
  `model`). The prompt and response schema (`SummaryPrompt`, `SummaryValidator`) are Gemini-shaped
  (`responseSchema`, `thinkingBudget`, `x-goog-api-key`); keep validation provider-neutral and move request shaping
  into the provider.
- Consider making switches runtime (DB `app_settings` rows with a short cache, like `ModerationSettingsService`)
  so a feature can be turned off during an incident without a redeploy or failover.
- Switches in Go ([README](README.md#modules)): every module has `FEATURE_<NAME>_ENABLED`, read once at start; a
  module that is off registers no jobs, so its jobs need no per-tick check. J16, J17 and J20 keep their own switches
  (`REVIEWS_SYNC_ENABLED`, `AI_SUMMARY_ENABLED`, `SHEET_RULES_ENABLED`) with their Kotlin meaning: the job is
  registered and does nothing while the switch is off. Sport automation (`sport_automation`) and ISU verification
  (`isu_verification`) get a switch they lack today.

### Go scheduler

`internal/platform/sched` (its package doc is the reference). What is in the code after wave 0, and how each kind
of Kotlin job maps onto it:

| Kotlin | Go |
|---|---|
| `@Scheduled(cron = ..., zone = "Europe/Moscow")` | `sched.Job{Cron: "<six fields>"}`: Spring's six-field syntax on the Europe/Moscow wall clock |
| `@Scheduled(fixedDelay = ..., initialDelay = ...)` | `sched.Job{Every: d, InitialDelay: i}`: the delay counts from the end of the previous run; `InitialDelay` only with `Every`, as in Spring |
| the single scheduler thread and the 1/0 executors | one goroutine per job: a slow job delays no other; a firing while the job's own run is going is skipped, not queued |
| J2 and J3 on one thread | the same non-empty `Group`: a firing while another job of the group runs is skipped |
| a job in every process | `Scope: sched.Local`; the zero value `Leader` fires only in the active instance ([multi-node.md](multi-node.md#backend)) |
| `kick()` (J18 after a submit, J20 after a request) | `Trigger(name)`: runs the job now under the same rules (not while it or its group runs, a Leader job only in the active instance), dropped otherwise; the planned firings do not move |
| missed ticks after a pause or a long run | not caught up: the next firing is computed from the current time; every job resumes from database state |

- When the lease is lost, the contexts of the running Leader jobs are cancelled at once and the jobs fire again on
  their schedule once the instance is active again. A job checks its context before every action in the world.
- A job that returns an error or panics is logged and fires again on its schedule.
- Local jobs in the code today, both registered by `internal/app`: `metrics.flush` (J15, every 60 s, first after
  60 s; plus the last flush of the shutdown, bounded by 5 s where Kotlin waited up to 10 s) and `auth.azp-counts`
  (J14, cron `0 0 * * * *`). Every other job is registered by its module in wave 1. The registry reload J10 works on
  process memory, so the plan is a Local job of connections.
- Planned for wave 1, not in the code yet: the catalog module gives J2 and J3 their shared group; the startup runs
  (J1 and J2 at startup, the ISU kick) become triggers fired when the instance becomes active, not at process start.
