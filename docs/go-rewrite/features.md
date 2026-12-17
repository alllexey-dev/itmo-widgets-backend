# Go rewrite: features, data layer and slicing

Snapshot: branch `go-rewrite-prep` with `dev` merged at `a94f74c` (2026-12-13, backend PRs #89-#91). Paths are relative to
`src/main/kotlin/dev/alllexey/itmowidgets/backend` unless they start with `src/`,
`docs/` or `internal/` (Go). The Kotlin paths are paths of the tag `v1.23.1`, the last Kotlin release: the tree
holds no Kotlin since the port, and the Gradle suites named below went with it. Numbers come from the sources, not
from the docs:

- main: 28,319 Kotlin lines (features 26,428, platform 1,853, `Application.kt` 38), 130 routes
  (`docs/openapi.json`), 51 JPA entities over 66 tables, 246 `@Query` (70 native, 23 `SELECT new`),
  ~90 derived finders, 20 files on `JdbcTemplate`/`NamedParameterJdbcTemplate`, 21 `@Scheduled` jobs.
- migrations: 43 files `V1`..`V44` (no `V23`), 1,902 lines; `V44__job_leader.sql` (35 lines) is the one the Go
  port adds (the leader lease and the work-lease columns, expand-only).
- tests: 47,040 lines (`src/test` 46,333, compat suites 493, architecture 214), 1,275 `@Test`.

## 1. Features

"Calls" is every class a feature imports from another feature (any layer); the
web-layer part of it is the allowlist `CROSS_FEATURE_WEB` in
`src/architectureTest/kotlin/dev/alllexey/itmowidgets/backend/ArchitectureTest.kt:128`,
the platform part is `PLATFORM_TO_FEATURE` at `:202`. Count = number of distinct classes.

| Package | Kt lines | Routes | Tables owned | Calls (features, what) | External | Size |
|---|---|---|---|---|---|---|
| `platform` | 1,853 | 0 (filters, envelope) | `stats_daily` | users (`JwtAuthFilter` -> `UserService`, `UserDetailsServiceImpl` -> `UserRepository`), moderation (`RestrictionCapability` in `ServiceExceptions.kt`) | ITMO.ID JWKS (RS256), proxy headers | L: two auth filters, daily counters with after-commit adds, outbound HTTP wrapper, stats period |
| `feature/app` | 150 | 2 `/api/app/**` (anonymous) | `app_settings` | admin (`web.AdminAppVersion`) | - | S: key/value settings with env fallback |
| `feature/push` | 1,150 | 2 `/api/device/**` | `push_devices` | users 2 (`User`, `UserService`), clients 2 (`ClientHeader`, `ClientActivityService`), app 1 (`AppPlatform`), sport 1 (`web.SportLessonDto` in `FcmModels.kt`), admin 2 (`LabelCount`, `web.AdminDevice` built in `DeviceRepository`) | Firebase Cloud Messaging (firebase-admin 9.7.0) | M: FCM data envelope per platform (`PushMessageFactory`), `X-App-Version` filter, conditional upserts |
| `feature/users` | 1,667 | 11 `/api/users/**` | `users`, `user_settings`, `user_roles`, `study_groups`, `user_study_groups`, `faculties`, `qualifications`; sequence `deleted_user_isu_seq` | social 2 (`FriendService`, `FriendshipNotificationService`), moderation 2 (`RestrictionService`, `web.UserRestriction`), clients 2, admin 4 (`AdminAccess`, rows `GraphUserRow`, `UserGroupRow`, `UserSummaryRow`) | ITMO.ID id token (groups claim) | L: privacy audiences and capabilities, id-token group sync with retry; `AccountDeletionService` (316 lines) writes 33 tables of 10 other features |
| `feature/social` | 583 | 8 `/api/friends/**` | `friendships` | users 8 (`UserData`, `UserProfile`, `RelationshipState`, privacy, profile), push 4 (`DeviceService`, `PushAlert`, `PushLocKeys`, `FcmPayload`), connections 3 (`ClientEventService`, `ClientReachability`, `ConnectionScope`), admin 1 (`GraphLinkRow`) | - | S: request/accept/block state machine plus notifications |
| `feature/schedule` | 799 | 4 `/api/schedule/**` | `schedule_lessons`, `schedule_flows` | users 8, social 1 (`FriendService`) | - | M: 22-column batch upsert of the uploaded snapshot, privacy-gated reads, friends on a lesson |
| `feature/sport` | 4,549 | 24 `/api/sport/**` (catalog 3, auto-sign 8, free-sign 7, sections 5, attempts 1) | `sport_lessons`, `sport_sections`, `sport_teachers`, `sport_time_slots`, `sport_buildings`, `sport_update_logs`, `sport_update_logs_new_lessons`, `sport_bookings`, `sport_auto_sign_entries`, `sport_free_sign_entries`, `sport_slot_subscriptions`, `sport_slot_occurrences`, `sport_attempts`, `sport_attempt_reports` | credentials 8 (`MyItmoGateway`, `MyItmoService`, DTOs), push 8 (incl. `DeviceRepository`, FCM payloads), users 4, connections 3, app 2 (`AppSettingStore`), clients 2, social 1, admin 2 (`SportErrorRow`, `SportOutcomeRow`) | MyITMO (via credentials) | XL: 7 cron jobs, queue rules and forecasts, alternating queue order, sections and occurrences, attempt reservation and reports, FCM fan-out |
| `feature/links` | 1,640 | 6 `/api/...` (`SubjectLinkController`) | `subject_links`, `subject_link_revisions`, `subject_link_votes`, `subject_link_pins` | moderation 19 (services, `ModerationTarget` SPI, entities, wire), reviews 5 (`IsuPotokCache`, ISU flow repositories, `ReviewVerificationKick`), schedule 2 (`FlowMembership`, `SubjectFlow`), users 4, admin 2 (`AdminLinkSummary`, `LabelCount`) | ISU (through the reviews ISU cache) | L: premoderated revisions, flow visibility, URL policy, FLOW-link ISU check queue, moderation target; a moderator's `APPROVE` with `flowId` rewrites a revision's audience (`SubjectLinkService.approvalFlow`, `write`): a `FLOW` revision moves to another of its `flow_options`, an `ALL` revision is narrowed to one and becomes `FLOW`, the link row follows while it still holds that revision's content, and the undo restores both from `prior_flow_id` (null = `ALL`) |
| `feature/sheets` | 1,227 | 2 `/api/links/{id}/sheet-rule` | `sheet_rules`, `sheet_rule_state` | links 3 (`SubjectLinkService`, `LinkVisibility`, `ResourceUrlPolicy`) | host `sheet-analyzer` over a unix socket | M: job state machine in 16 native updates, socket protocol, budget |
| `feature/moderation` | 2,110 | 7 `/api/moderation/**` + notice | `moderation_cases`, `moderation_decisions`, `moderation_decision_reverts`, `moderation_reports`, `moderation_settings`, `user_restrictions`, `moderation_notices` | users 4, push 3, links 2 (`web.SubjectLink`, `web.SubjectLinkRevision`), reviews 3 (`TeacherDisplayNames`, review wire types), admin 8 (`AdminAccess`, `AdminModerationService` used by `ModerationController`, rows, summaries) | - | L: cases, decisions with prior-state snapshots and a revert window, advisory locks per target type, notice queue with `SKIP LOCKED` |
| `feature/reviews` | 4,496 | 7 `/api/...` (`TeacherReviewController`) | `teacher_reviews`, `teacher_review_revisions`, `teacher_review_votes`, `teacher_review_flows`, `external_teacher_reviews`, `external_teacher_review_votes`, `external_review_sync_state`, `teacher_summaries`, `teacher_summary_state`, `isu_flows`, `isu_flow_members`, `isu_flow_teachers` | moderation 19, credentials 6 (`MyItmoGateway` personality, `ServiceCredentialStore`, `ServiceCredentialReplaced` event), links 4 (`FlowLinkCheck`, `FlowLinkIsuQueue`, `FlowReaders`, `web.ResourceVoteRequest`), schedule 2 (`LessonRepository`, `UserSubjectFlowRepository` directly), sport 1 (`SportLessonRepository` directly), users 4, admin 4 (`AdminAuditService`, `AdminReviewSummary`, `LabelCount`) | ISU HTML (jsoup, Keycloak cookie), Reviews project API, Gemini via HTTP proxy, MyITMO personality | XL: 4 jobs, three upstreams, scraping, AI summary validation, verification queue |
| `feature/admin` | 3,011 | 41 `/api/admin/**` (system 10, moderation 8, reviews 8, users 5, stats 5, connection-clients 2, audit 1, dashboard 1, friends 1) | `admin_audit` | all 13 others: moderation 22, reviews 22, connections 13, sport 12, users 7, credentials 7, links 4, push 3, activity 3, social 3, app 2, clients 2, sheets 2; 18 foreign repositories directly (list: `grep Repository feature/admin/service/*.kt`) | - | L: wide and shallow; composes every feature's statistics and admin rows |
| `feature/connections` | 3,382 | 16 (`/api/pair/**` 5, `/api/users/me/**` 6, `/api/client/**` 5) | `connections`, `connection_users`, `connection_events`, `connection_pair_challenges`, `connection_clients`, `connection_client_grants`, `connection_client_keys`, `connection_client_assertions` | push 4 (`DeviceService`, `PushAlert`, `PushLocKeys`, `PushProvider`), users 2 (`UserRepository`, `UserService`), clients 2, app 1 | ITMO.ID sessions (`sid`), Ed25519 JWS (identity tokens, `/api/pair/jwks`), client assertions | XL: pairing protocols 1 and 2, token hashing, scope table, per-user event log with long-poll (`DeferredResult`), 3 jobs |
| `feature/clients` | 515 | 0 (filter `X-Client`) | `client_installs`, `stats_clients_daily` | push 1 (`ClientVersion`) | - | S: header parsing, upsert, nightly rollup |
| `feature/activity` | 439 | 0 (filter) | `stats_people_daily`, `stats_user_active_weeks` | clients 1, connections 1, push 1 (last-seen sources), users 1 (`UserStatistics`) | - | S: active-week filter, nightly job, cohorts |
| `feature/credentials` | 710 | 0 | `service_credentials` | admin 2 (`AdminAuditService`, `AdminAuditAction`) | MyITMO + ITMO.ID refresh through `dev.alllexey:my-itmo-api` 2.5.1 (Ktor) | M: the library must be reimplemented in Go for 5 calls (`MyItmoGateway.kt:13`) and token refresh/rotation |

Cycles that Go will not compile as-is: users <-> social, users <-> moderation,
links <-> moderation, reviews <-> moderation, links <-> reviews, push <-> sport,
and admin <-> {app, credentials, links, moderation, push, reviews, social, sport,
users}. Section 6 breaks them with ports.

Re-homing needed to break them (do it in wave 0, not in feature agents):

- `admin/service/AdminAccess.kt` (role checks used by users, moderation, admin) -> users port `Roles`.
- `admin/service/AdminAuditService.kt` (writer used by credentials, reviews, admin) -> `internal/platform/audit`.
- `admin/service/AdminModerationService.kt` used by `moderation/web/ModerationController.kt` -> case listing and decisions move into moderation; the admin page calls moderation.
- `admin/persistence/AdminRows.kt` rows built by users, social, sport, links, reviews, push, moderation -> the provider's `internal/ports` file (`LabelCount`, returned by several providers, in `internal/ports/shared.go`).
- Direct foreign repositories (reviews -> schedule `LessonRepository`, `UserSubjectFlowRepository`, sport `SportLessonRepository`; sport -> push `DeviceRepository`; links -> reviews ISU repositories; admin -> 18 repositories) -> methods on the owner's port.
- `ClientHeader`, `ClientKind` (clients), `AppPlatform` (app), `ClientVersion` (push), used by 5 features and 3 filters -> `internal/platform/client`.

What `internal/ports` settled in wave 0 where the table above follows the Kotlin packages (the doc comments of
`internal/ports/*.go` and `internal/ports/doc.go` are the reference):

- Sport is two modules: `sport` (catalog, `internal/feature/sport/catalog`, U4) and `sport_automation` (queues,
  `internal/feature/sport/queue`, U5). They never import each other: the queue reads lessons through
  `SportLessons`, the catalog jobs J2 and J3 run the queue passes through `SportQueueRuns`, and the catalog reads
  queue entries through `SportQueueEntries`. The expiry jobs J4 and J5 and the attempt retention J7 touch only queue
  tables and belong to the queue module; so do the sport statistics (`SportQueueAdmin`), which read the queue
  tables. J1, J2, J3 and J6 stay in the catalog.
- Reviews is four modules that reach each other only through ports: `reviews` (own reviews, U8), `isu_verification`
  (`reviews/isu`), `reviews_sync` (`reviews/sync`) and `ai_summary` (`reviews/summary`), the last three U9.
- `links/service/FlowReaders.kt` (who may read FLOW links, with its queue of flows waiting for a member fetch) moves
  to the ISU unit behind `IsuFlowMembers`, so links no longer reads the ISU tables; the ISU job reaches the FLOW-link
  checks of links through `FlowLinkIsuQueue`, and links and reviews kick the ISU job through `IsuVerificationKick`.
- The `ServiceCredentialReplaced` event becomes `CredentialReplacedListener`, a port of credentials that the ISU unit
  implements: credentials calls its listeners after the replacement commits, so the dependency points from
  credentials to the listener, not from reviews to credentials.
- The moderator part of `AdminModerationService` moves into moderation as `ModerationAdmin`; the legacy
  `PUT /api/moderation/settings` of `ModerationController` calls it inside moderation instead of calling admin.
- Reviews' direct reads of schedule and sport repositories become `TeacherLessons` (schedule) and `SportCoaches`
  (catalog).

## 2. Shared wire types

All 57 entries of `CROSS_FEATURE_WEB` are wire types composed across features.
In Go they live in `internal/wire`, one file per origin, written in wave 0 by
copying the Kotlin fields exactly; afterwards only the origin feature's agent
edits its file. Feature packages import `internal/wire` and `internal/ports`,
never each other.

| Go file | Types (Kotlin origin) | Used by |
|---|---|---|
| `internal/wire/users.go` | `UserData`, `GroupData`, `UserCapabilities`, `UserProfile`, `RelationshipState` (`users/web/`) | social, schedule, links, reviews, moderation, admin |
| `internal/wire/fcm.go` | `FcmPayload` (type + payload), `FcmTypedWrapper`, `SportFreeSignLessonsPayload`, `SportAutoSignLessonsPayload`, `SportLessonDto` (`push/web/FcmModels.kt`, `sport/web/SportQueueModels.kt:16`), `PushAlert`, `PushLocKeys` (`push/service/`) | push, sport, social, moderation, connections |
| `internal/wire/moderation.go` | `ModerationCaseTarget` (discriminator `targetType`: `SubjectLinkTarget`, `TeacherReviewTarget`), `SubmitterHistory`, `ModerationReportRequest`, `ModerationDecisionRequest`, `ModerationSettings`, `ModerationCase`, `UserRestriction`, `RestrictionCapability` and the other moderation enums | moderation, links, reviews, users, admin, platform errors |
| `internal/wire/links.go` | `SubjectLink`, `SubjectLinkRevision`, `SubjectLinkStatus`, `ResourceVoteRequest` | links, moderation, reviews, admin |
| `internal/wire/reviews.go` | `ModeratedTeacherReview`, `TeacherReviewRevision`, `TeacherSummary`, `StrictBool` (`StrictBooleanDeserializer`, `reviews/web/TeacherReviewModels.kt:136`) | reviews, moderation, admin |
| `internal/wire/admin.go` | `AdminLinkSummary`, `AdminReviewSummary`, `AdminDevice`, `AdminAppVersion` | links, reviews, moderation, push, app, admin |
| `internal/ports/<provider>.go` (not `internal/wire`: they never reach the wire) | `UserSummaryRow`, `GraphUserRow`, `UserGroupRow` (`users.go`), `GraphLinkRow` (`social.go`), `UserCountRow`, `AdminRestrictionRow` (`moderation.go`), `SportOutcomeRow`, `SportErrorRow` (`sportcatalog.go`), `LabelCount` (`shared.go`); `TargetCountRow` and `CaseOutcomeRow` have no port type of their own (the admin case outcome is `wire.AdminCaseOutcome`) | admin and the providers |
| `internal/wire/connections.go` | `ConnectionScope` (wire strings via `@get:JsonValue`) | connections, social, sport |
| `internal/platform/client` | `ClientHeader`, `ClientKind`, `AppPlatform`, `ClientVersion` | clients, push, connections, sport, users, admin |

JSON conventions (wave 0 implements them once in `internal/platform/jsonx`):

- Envelope `{success, data, error{message, code}}` (`platform/error/ApiResponse.kt`); `error: null` on success, `data: null` on error.
- HTTP bodies keep `null` fields (no `omitempty` on nullable fields); FCM `data` omits nulls (`docs/contracts/compatibility.md:94`).
- `Instant`: UTC `Z`, `DateTimeFormatter.ISO_INSTANT` (fraction only when non-zero, in 3-digit groups); `OffsetDateTime`: with offset and seconds (`12:00:00+03:00`); `LocalDate` `2026-12-09`; `LocalTime` `08:20:00`. Truncate clock values to microseconds (PostgreSQL precision).
- Enums: Kotlin constant names, except enums with `@get:JsonValue` (`ErrorCode`, `ConnectionScope`). Sport queue entries carry `type` `free`/`auto` without `@JsonTypeInfo`.
- Request reading (`platform/config/JacksonConfig.kt`): unknown fields ignored, `null` for a primitive reads as zero, trailing content ignored (use one `json.Decoder.Decode`). A missing non-null Kotlin field without a default and an unknown enum name are 400 `invalid_request`: Go decoding needs explicit required-field and enum checks.
- Error mapping: `platform/error/GlobalExceptionHandler.kt:16-92`; unique violation -> 409 `conflict` only when `SafeDiagnostics.isExpectedUniqueConflict`, else 500.

## 3. Data layer

### How persistence is done

- Spring Data JPA (Hibernate 7.4.5, Flyway 12.4.0, pgjdbc 42.7.13 in the 1.9.1 jar), `ddl-auto=validate`, `open-in-view=false`, `hibernate.jdbc.time_zone=UTC` (`src/main/resources/application.properties`).
- 50 repository interfaces: 246 `@Query`, of which 70 native SQL (copy as-is) and 176 JPQL (rewrite: entity and field names -> tables and snake_case columns, Spring's `CamelCaseToUnderscoresNamingStrategy`; `SELECT new` -> row structs); ~90 derived finders (`findBy...`, `existsBy...`, `deleteBy...`) to rewrite by name.
- JDBC: 20 files run SQL directly (all statistics repositories, `ClientEventStore`, `ConnectionClientRepository`, `SportAttemptService`, `SportCatalogService`, `LessonService`, `AccountDeletionService`, `platform/metrics`, `platform/stats/StatsQueries.kt`). Tables without an entity: the 8 `connection_*`/`connections` except 2, `sport_attempts`, `sport_attempt_reports`, `stats_*`, `user_study_groups` (join table), `sport_update_logs_new_lessons` (join table).
- Read the DDL from the migrations, not from the entities: entities omit columns Hibernate `validate` ignores.

### Mapping features

| Feature | Where | Go equivalent |
|---|---|---|
| Ids | UUID assigned in code (`UUID.randomUUID()`, e.g. `users/model/User.kt:8`) on most entities; `GENERATED BY DEFAULT AS IDENTITY` on 8 tables, all sport: `sport_auto_sign_entries`, `sport_free_sign_entries`, `sport_bookings`, `sport_update_logs` (V1), `sport_slot_subscriptions`, `sport_slot_occurrences` (V18), `sport_attempts`, `sport_attempt_reports` (V41, JDBC only); SQL `gen_random_uuid()` in places | `uuid.New()`; `INSERT ... RETURNING id` |
| Sequences | `deleted_user_isu_seq` (V14), `-nextval(...)` in `users/service/AccountDeletionService.kt:58` | same SQL |
| Composite keys | `@EmbeddedId` on 9 tables (`schedule_flows`, `subject_link_votes`, `subject_link_pins`, `user_roles`, `teacher_review_votes`, `teacher_review_flows`, `external_teacher_review_votes`, `isu_flow_members`, `isu_flow_teachers`) | plain columns |
| Shared PK | `user_settings` `@MapsId` (`users/model/UserSettingsEntity.kt:20`) | insert with the user's id |
| Embedded | `SportAutoSignEntity` prediction snapshot (`sport/model/SportPredictionSnapshot.kt`, `target_*`, `updatable = false`); `ModerationDecisionEntity.prior` (`moderation/model/TargetState.kt:19,66`, `prior_*`; `prior_flow_id` also records a link revision's audience: a flow means `FLOW`, none means `ALL`) | flatten into the row struct; never update the snapshot |
| Enums | 52 `@Enumerated(EnumType.STRING)`, no ordinals; values pinned by 196 `CHECK` clauses | Go string constants with exactly the Kotlin names |
| JSON | `jsonb`: `sheet_rules.rule` (`sheets/model/SheetRuleEntity.kt:22`), `connection_pair_challenges.requested_grants` (`connections/model/PairChallengeEntity.kt:44`), `connection_events.payload` (`connections/persistence/ClientEventStore.kt:46`), `subject_link_revisions.flow_options` (V37); all mapped as `String` | `json.RawMessage`/`[]byte`, `CAST($1 AS jsonb)` |
| Arrays | `connections.itmo_grants text[]` (`connections/model/ConnectionEntity.kt:41`); `= ANY(?)` parameters in JDBC | `[]string`, `[]uuid.UUID` (pgx native) |
| Bytes, fixed chars | 4 `bytea` (key commitments, sealed bundles); `char(64)` token hashes (`SqlTypes.CHAR`) | `[]byte`; string of exactly 64 chars |
| Time | 142 `timestamp(6) with time zone`, 12 `date`, 6 `time` (`schedule/model/LessonEntity.kt:28-52`) | `time.Time` in UTC; `pgtype.Date`/`Time` or own types |
| Relations | `@ManyToOne(LAZY)` almost everywhere, including onto `User` from friendships, devices, moderation, reviews, links, sport | load ids only; join explicitly where the service reads the other side |
| Eager fetch | JPA default EAGER `@ManyToOne` on `SportLesson.section`, `.teacher` (`sport/model/SportLesson.kt:32,57`), explicit EAGER `SportLesson.timeSlot` (`:48`), `GroupEntity.faculty`/qualification (`users/model/GroupEntity.kt:18,22`), `User.settings` (`users/model/User.kt:58`); entity graphs `users/persistence/UserRepository.kt:17` (groups + faculty) and `:86` (settings + groups + faculty) | the store returns that joined shape; controllers rely on it after the tx (no open-in-view) |
| Collections | `User.groups` `@ManyToMany` via `user_study_groups` (`User.kt:46`); `SportUpdateLog.newLessons` `@OneToMany @JoinTable` (`sport/model/SportUpdateLog.kt:51`) | explicit join-table inserts/deletes |
| Optimistic locking | none: no `@Version` anywhere | nothing to port |

### Transactions

- 111 `@Transactional`, 106 `readOnly`, 26 `REQUIRES_NEW` (12 of them read-only), 14 `NOT_SUPPORTED`, 2 `MANDATORY`; no isolation is set, so all run at PostgreSQL's READ COMMITTED. Non-default propagation sits in 29 files: `credentials/service/ServiceCredentialStore.kt` (5), `reviews/service/IsuPotokCache.kt` (4), `reviews/service/ReviewVerificationStore.kt` (4), every sport notification service, `users/service/GroupService.kt`, `users/service/UserRegistrationService.kt` (2), `links/service/FlowLinkIsuQueue.kt` (2), `sheets/service/SheetRuleStore.kt` (2), and others (`grep -rn Propagation`).
- Programmatic transactions (`TransactionTemplate`) in 6 files: `admin/service/AdminAiSummariesService.kt`, `AdminModerationService.kt`, `AdminAuditPageService.kt`, `sport/service/SportAgentBookedNotificationService.kt`, `connections/service/ClientPollService.kt`, `ConnectionRetention.kt`.
- After-commit hooks: `platform/metrics/DailyCounters.kt:54` (counter adds only after commit), `connections/service/ClientEventService.kt:43` (wake long-polls after commit).
- Rule kept from the architecture doc: no upstream I/O inside a transaction; asserted with `isActualTransactionActive` in `sheets/service/SheetAnalyzerClient.kt:71`, `reviews/service/{GeminiClient,ReviewsApiClient,IsuClient,OfficialPersonNamesSource}.kt`, `moderation/service/ModerationSettingsService.kt`. Go: `db.InTx(ctx)` check in the outbound client.
- Retry: `users/service/GroupService.kt:31` (`@Retryable` 5 attempts, 50 ms, each in `REQUIRES_NEW`) around concurrent group upserts.
- Spring event: `ServiceCredentialReplaced` published in `credentials/service/ServiceCredentialStore.kt:137`, handled synchronously by `reviews/service/IsuVerificationService.kt:81`.
- Go needs (wave 0, `internal/platform/db`): tx carried in `context.Context`; `InTx` (join or begin), `InNewTx` (separate connection; pool size must allow nesting), `NoTx` (run on the pool even inside a tx), `MustTx`; `AfterCommit(ctx, fn)`; read-only tx (`BEGIN READ ONLY`); a store helper `db.Q(ctx)` returning the current tx or the pool.

### Hibernate behaviour Go must do explicitly

- Dirty checking: services mutate loaded entities and rely on the flush at commit. Every such mutation becomes an explicit `UPDATE`. Grep each service for assignments to entity fields inside `@Transactional` methods.
- `save()` of an entity with an assigned UUID is a merge: `SELECT` then `INSERT` or a full-row `UPDATE`. Go chooses `INSERT` or `UPDATE` explicitly.
- `@DynamicUpdate` on `connections/model/ConnectionEntity.kt:20`: only changed columns are written, so concurrent writers to other columns are not overwritten. Go updates only the changed columns there.
- Auto-flush before queries: pending entity changes are flushed before a JPQL/native query in the same tx; Go must order its statements the same way.
- `clearAutomatically` on `@Modifying` queries in 10 repositories (e.g. `sheets/persistence/SheetRuleRepository.kt`, `reviews/persistence/TeacherSummaryRepository.kt`): the reread after a bulk update must see the new values; Go always rereads. Explicit `entityManager.flush()` in `users/service/GroupService.kt:81` and `users/service/UserGroupUpdater.kt:29`.
- Cascade and orphan removal: only `User.settings` (`users/model/User.kt:58`, `CascadeType.ALL`, `orphanRemoval`): creating a user creates `user_settings`. Votes, pins, review flows and ISU flow teachers cascade in the database (`ON DELETE CASCADE`), not in Hibernate.
- No `@PrePersist`/`@PreUpdate`/`@CreationTimestamp`/auditing: timestamps are set by services from the injected `Clock` (some SQL uses `CURRENT_TIMESTAMP`, e.g. `users/persistence/UserRepository.kt:31`).
- `ddl-auto=validate` fails startup on schema drift; Go replaces it with the migration runner's validation plus a startup check that the history is at least at the version the binary knows.

### Locks and concurrency (pessimistic only)

- Row locks: `users/persistence/UserRepository.kt:23,26`, `users/service/AccountDeletionService.kt:32`, `links/persistence/SubjectLinkRepository.kt:52`, `reviews/persistence/TeacherReviewRepository.kt:18,23`, `moderation/persistence/ModerationCaseRepository.kt:25`, `connections/persistence/ClientEventStore.kt:22`, `connections/persistence/ConnectionClientRepository.kt:62`, `sport/service/SportAttemptService.kt:71`, `credentials/persistence/ServiceCredentialRepository.kt:11` (`PESSIMISTIC_WRITE` = `SELECT ... FOR UPDATE`).
- Advisory xact locks, keys must stay byte-identical: `moderation/persistence/ModerationCaseRepository.kt:17` (`hashtextextended('moderation:' || type, 0)`), `reviews/persistence/ExternalReviewSyncStateRepository.kt:12` (`'reviews:' || provider`), `users/service/AccountDeletionService.kt:29-30`.
- Queue: `moderation/persistence/ModerationNoticeRepository.kt:14` (`FOR UPDATE SKIP LOCKED`).
- Upserts: 24 `ON CONFLICT` sites in 19 files.
- In-memory state that assumes one instance: long-poll wake-ups (`connections/service/ClientEventSignals.kt`), `platform/ratelimit/WindowLimiter.kt`, daily counters flushed once a minute (`platform/metrics/DailyCounterFlusher.kt`).

### Trickiest queries

| file:line | Why |
|---|---|
| `feature/moderation/persistence/ModerationStatisticsRepository.kt:36` | CTEs over `generate_series`, `AT TIME ZONE :zone`, `FILTER`, running backlog via `SUM() OVER` |
| `feature/schedule/service/LessonService.kt:69` | 22-column batch `INSERT ... ON CONFLICT (user_isu, pair_id) DO UPDATE` |
| `feature/admin/persistence/AdminUserSearchRepository.kt:45` | JPQL with nullable filter params, `LIKE ... ESCAPE '!'`, `EXISTS` over groups, roles and restrictions in force (`RESTRICTION_IN_FORCE` in moderation persistence) |
| `feature/push/persistence/DeviceRepository.kt:96` | conditional `UPDATE` with `IS DISTINCT FROM` and a per-user count guard |
| `feature/push/persistence/DeviceRepository.kt:127` | `INSERT ... SELECT ... WHERE NOT EXISTS ... ON CONFLICT DO NOTHING` |
| `feature/clients/persistence/ClientInstanceRepository.kt:22` | upsert whose `DO UPDATE` has a `WHERE` (same user only) |
| `feature/links/persistence/SubjectLinkRepository.kt:70` | `LEFT JOIN LATERAL` newest revision, status `CASE`, into `LabelCount` |
| `feature/users/persistence/UserStatisticsRepository.kt:88` | `DISTINCT ON`, `GROUPING SETS`, `GROUPING()`, `= ANY(:selected)` |
| `feature/sport/persistence/SportStatisticsRepository.kt:53,180` | `UNION ALL` CTE of both queues, `percentile_cont` |
| `feature/sport/persistence/SportAutoSignEntryRepository.kt:107` | JPQL `SELECT new ...sport.web.SportAutoSignQueue` with `GROUP BY` (wire type built in persistence) |
| `feature/sport/service/SportAutoQueueOrder.kt:25` | alternating section/manual order, config `itmowidgets.sport.sections.queue-order` |
| `feature/users/service/AccountDeletionService.kt:29-58,160,244` | advisory locks, placeholder user from a sequence, `UPDATE ... FROM (SELECT DISTINCT ON ...)` re-pointing links and reviews; mirrors `docs/ops/account-deletion.sql` |
| `feature/connections/persistence/ClientEventStore.kt:20-60` | per-user sequence by `INSERT ... ON CONFLICT DO NOTHING` + `FOR UPDATE`, jsonb payload, dedup key |
| `feature/moderation/persistence/ModerationNoticeRepository.kt:14` | `FOR UPDATE SKIP LOCKED` batch |
| `feature/sheets/persistence/SheetRuleRepository.kt:108` | one of 16 native state transitions, `CAST(:rule AS jsonb)` |
| `feature/connections/persistence/PairChallengeRepository.kt:81`, `ConnectionStatisticsRepository.kt:18` | pairing state updates; funnel statistics |
| `feature/users/persistence/GroupRepository.kt:15`, `FacultyRepository.kt:14`, `QualificationRepository.kt:14` | native upserts raced by concurrent sign-ins (see the retry above) |
| `platform/stats/StatsQueries.kt` | period parameters and row mappers every statistics query shares |

## 4. Migrations

### Today

- Files `migrations/V<n>__<description>.sql`; `V1`..`V44`, `V23` absent, no repeatable or undo scripts, no callbacks, no `${` placeholders, no `CONCURRENTLY`, no explicit `BEGIN`/`COMMIT`; `V21` and `V39` contain non-ASCII (UTF-8) text.
- Settings (`application.properties`): `validate-on-migrate=true`, `validate-migration-naming=true`, `baseline-on-migrate=false`, `clean-disabled=true`, no `outOfOrder`; Spring's default `ignoreMigrationPatterns=*:future`, so an image runs against a database migrated by a newer one (image-only rollback, `docs/ops/database.md`).
- `flyway_schema_history` (public): `installed_rank int PK`, `version varchar(50)`, `description varchar(200)`, `type varchar(20)` (`SQL`), `script varchar(1000)` (file name), `checksum int`, `installed_by varchar(100)` (`current_user`), `installed_on timestamp default now()`, `execution_time int` (ms), `success boolean`; index `flyway_schema_history_s_idx` on `success`. `description` is the part after `__` with `_` -> space.
- Checksum (verified with `flyway-core-12.4.0` `ChecksumCalculator` against a Python port for all 42 files): CRC32 over the UTF-8 bytes of each line without its terminator, lines split on `\n`, `\r\n` or `\r` (Java `BufferedReader.readLine`), BOM removed from the first line, stored as signed int32. Not Python `splitlines()` (it also splits on `\x0b`, `\x0c`, `\u2028`).
- Flyway runs each PostgreSQL migration in its own transaction, under a session advisory lock.
- Tests: `src/test/.../platform/migration/` (42 classes `V<n><Name>Test`, 87 tests, plus `FlywaySchemaTest`: no baseline, clean disabled, checksum tamper fails, failed row fails).

Golden checksums (Go runner test data). `V1`..`V43` are Flyway's; `V44` is computed by the Go runner
(`migrate.Embedded().Scripts()`), whose algorithm reproduces all 42 Flyway values:

```text
V1 2141784825    V2 1413684701    V3 -1417092174   V4 1569685034    V5 -931902261
V6 2103221731    V7 1610620824    V8 -757901707    V9 1329266436    V10 1915682821
V11 -1149487857  V12 345323051    V13 1843899553   V14 -762526339   V15 -1338178537
V16 -529977722   V17 -297503586   V18 981251643    V19 -2079754256  V20 237316105
V21 -2016512937  V22 -1388758274  V24 -661145745   V25 691295798    V26 1301905575
V27 1927704445   V28 -1632223415  V29 704347694    V30 1566763683   V31 1545984651
V32 -1504047617  V33 -2036756537  V34 -91238154    V35 1379401005   V36 -1201622293
V37 2114205931   V38 843408855    V39 -115470765   V40 1864904193   V41 -2116792248
V42 636955585    V43 -739277631   V44 747923740
```

### Options

| | A. Flyway-compatible runner in Go | B. Switch tool (goose, golang-migrate, Atlas) with a baseline at V43 | C. Flyway CLI container before the Go backend |
|---|---|---|---|
| What | ~300 lines in `internal/platform/migrate`: embed the same `V*.sql`, parse version/description, compute the checksum above, `pg_advisory_lock`, validate (checksum, description, type; applied-but-missing fails; pending below max applied fails; failed row fails; applied future versions ignored), apply each pending file in its own tx via simple-protocol `Exec` (multi-statement), insert the history row | rename new files to the tool's format, create its table at cutover with V43 marked applied; old files stay for the Kotlin image | `flyway/flyway:12` one-shot compose service (`depends_on: service_completed_successfully`) |
| History | same table, same rows | second table; `flyway_schema_history` frozen at V43 | same |
| Rollback to Kotlin image | image-only, both ways: Kotlin Flyway validates Go-written rows (identical checksums) and ignores future ones | image-only until the first new migration; after it the histories diverge | image-only |
| Checksum safety | kept | lost (goose, golang-migrate) or different (Atlas `atlas.sum`) | kept |
| Risk | checksum/description drift; covered by the golden list and one cross-check | manual baseline in production, against the "never baseline" rule in `docs/ops/database.md` | JVM image in the deploy, Go tests need Docker Flyway too |
| Cost | 1 wave-0 task + tests | tool setup + cutover runbook + doc rewrite | compose change, no Go code |

Recommendation: A. It keeps one history, keeps every rule in `docs/ops/database.md`
as written, and keeps image-only rollback between Kotlin and Go in both
directions during the switch. Embed the files where they are: `go.mod` at
the repository root and a Go file next to the scripts, `migrations/migrations.go`,
with `//go:embed *.sql` (embed cannot reach parent directories). Runner rules: reject a file containing `${` or `CONCURRENTLY`
(Flyway would treat them differently); keep `installed_by = current_user`.
Checks: unit test against the golden list; in wave 2 migrate an empty database
with the Go runner and run Kotlin's `Flyway.validate()` against it once (and the
reverse). C is the fallback if the runner is not done by cutover.

## 5. Tests

Per feature (files/tests; "web" = MockMvc controller and security tests, "pg" = Testcontainers PostgreSQL 17):

| Feature | Unit | Web | PG | Kt test lines | Contract fixtures |
|---|---|---|---|---|---|
| activity | 5/18 | - | - | 615 | - |
| admin | 3/9 | 1/13 | 11/61 | 4,799 | `http/admin/` 41 |
| app | 1/5 | 1/7 | - | 225 | `http/app/` 3 |
| clients | 2/10 | - | 1/4 | 336 | - |
| connections | 8/23 | 2/13 | 4/32 | 3,037 | `http/connections/` 14, `http/client/` 5, `fcm/DEVICE_CONNECTED_PAYLOAD` |
| credentials | 1/17 | - | 2/21 | 1,069 | - |
| links | 2/10 | 1/8 | 4/43 | 2,047 | `http/links/` 6, 3 requests |
| moderation | 6/31 | 1/8 | 6/27 | 2,692 | `http/moderation/` 7, 3 requests, `fcm/MODERATION_NOTICE_PAYLOAD` |
| push | 6/46 | 1/2 | 2/12 | 1,359 | `http/device/` 3, 3 requests |
| reviews | 11/84 | 1/9 | 11/95 | 5,764 | `http/reviews/` 7, 1 request |
| schedule | 2/9 | 1/11 | 5/21 | 1,392 | `http/schedule/` 4, 1 request |
| sheets | 3/17 | 1/5 | 2/19 | 1,012 | `http/sheets/` 2 |
| social | 2/12 | - | 2/6 | 698 | `http/friends/` 8, `fcm/FRIENDSHIP_EVENT_PAYLOAD` |
| sport | 19/183 | 3/10 | 3/22 | 6,478 | `http/sport*/` 25, 7 requests, 3 `fcm/SPORT_*` |
| users | 4/12 | 3/37 | 6/33 | 3,087 | `http/users/` 12, 4 requests |
| platform | 10/49 | 3/27 | 47/112 (42 migration classes) | 7,692 | `errors/` 4 |
| contract | - | 6/18 (parameterized over all fixtures) | - | 3,705 | `index.json` |

Other suites: `src/compatCore120Test`, `src/compatCore170Test` (released Core
1.2.0/1.7.0 decode the fixtures, JVM only); `src/architectureTest` (Konsist
package rules). Support code: `src/test/.../testing/` (fake clock, fake MyITMO,
test users, connections, keys).

Language-neutral assets and how Go uses them (`internal/testkit/contract`, wave 0):

- `contract/http/**`, `fcm/*`, `errors/*`, `index.json` (137 + 6 + 4 files): (1) round-trip test per fixture: decode into the Go wire type with unknown fields disallowed, re-encode, compare semantically (rules in `contract/README.md`: key order ignored, ISO instants equal by instant and offset, `08:20` = `08:20:00`); proves field names, nullability and enums without any service. (2) golden handler test: the route with fake ports returning the sample data of `src/test/.../contract/ContractSamples.kt` (973 lines) and `AdminWebContractSamples.kt` (673 lines), ported per feature, compared with the fixture. Index coverage test like `ContractIndexTest`: every non-admin route has a fixture, every fixture's `method`+`path` exists in the router.
- `contract/requests/*.json` (22): decode with the Go request decoder; must succeed and populate the fields (Gson output: declaration order, nulls omitted, `LocalTime` `08:20`).
- `docs/openapi.json`: route-set equality (method + path template; Spring `{id}` = Go 1.22 `ServeMux` syntax) and tag -> feature package ownership; optional response schema validation with kin-openapi.
- SQL: the migrations (runner tests), `docs/ops/account-deletion.sql` (runbook test like `AccountDeletionRunbookTest`), native SQL strings copied from Kotlin.
- Not reusable as code: MockMvc security tests (15 `*SecurityTest.kt`; port as table tests: method, path, credential kind -> status and `error.code`), JPA/PG tests (port the scenarios), migration tests (the schema is already applied; Go only tests the runner), compat suites (went with the Kotlin code).
- Go PG harness: testcontainers-go `postgres:17-alpine`, one container per `go test` process, migrate once into a template database, `CREATE DATABASE t_<n> TEMPLATE ...` per test. The container stops and removes itself ten seconds after its test process is gone, however it ended, so nothing is left behind with Ryuk switched off.

## 6. Slicing for parallel agents

### Go layout (fixed by wave 0)

```text
go.mod                                 repo root
migrations/migrations.go               embeds the V*.sql scripts next to it
cmd/backend/main.go                    wave 0
internal/app/app.go, modules.go        composition root: modules, HTTP chain, lease, migrations, shutdown
internal/app/wire_<module>.go          one per module (19); only that module's unit edits it
internal/platform/{config,db,migrate,jsonx,apierr,httpx,auth,client,metrics,stats,outbound,ratelimit,clock,sched,audit}
internal/platform/{module,health,leader}  module shape, /api/health and /api/ready, leader lease
internal/wire/<origin>.go              shared wire types (section 2)
internal/ports/<provider>.go           interfaces each feature offers others; owner edits only
internal/feature/<module dir>/...      implementation; imports platform, wire, ports only
                                       (sport/catalog, sport/queue, reviews, reviews/{isu,sync,summary} are separate modules)
internal/archtest                      package-rule test
internal/testkit/{pgtest,contract,fakes,clock}   fakes: in-memory security ports and an ITMO.ID realm
internal/testkit/apitest               modules served under the real security chain over the fakes
```

Rules: a feature package never imports another feature package (the
package-rule test in `internal/archtest` checks it by parsing the imports of
every non-test file, so it needs no build); `platform` imports no feature;
only `internal/app` and `cmd` import features; the test kit is for tests only;
time only from the injected clock; a unit that needs a new port
method adds it to the provider's `internal/ports` file and tells that unit's
agent, who implements it.

### Wave 0: skeleton

Done: it compiles, and `go build`, `go vet` and `go test ./...` pass (PostgreSQL tests included).

- 0a runtime: `internal/platform/*` as listed above. Config from the same env names; the pgx pool and the tx
  helpers of section 3; the Flyway-compatible runner with the golden checksums; the router on `ServeMux` and the
  chain in Kotlin order (body read deadline, node and probes, HTTP counter, 2 MiB body limit, security headers,
  connection auth, ITMO.ID auth, authorization, recording hooks); `apierr`, `jsonx`, auth against the ports
  `UserIdentity`, `ConnectionResolver`, `ClientSessions`; daily counters and the minute flush; `StatsPeriod`,
  `UsageSource`; the outbound client; `WindowLimiter`; the scheduler; the admin audit writer; the leader lease and
  the probes; `cmd/backend` and `internal/app` (modules, switches, migrations under the lease, ordered shutdown);
  migration `V44`. The deliberate differences from Kotlin are in
  [platform.md](platform.md#go-differences).
- 0b contracts: `internal/wire/*` and `internal/platform/client` with the fixture round-trip tests;
  `internal/ports/*` with the re-homings of section 1; one stub per module under `internal/feature` (it registers
  no routes and no jobs) and its `internal/app/wire_<module>.go`; the package-rule test; the route-set test.
- Route-set test (`internal/app/routes_test.go`): every registered route must be an operation of
  `docs/openapi.json`, and every operation must be registered. The two Go-only probes are allowlisted. It was
  green over a list of pending operations during waves 0 and 1 (130 entries after wave 0, 42 after wave 1); wave 2
  registered the rest and removed the list, so the test is strict with no switch. `TestContractIndex`
  (`internal/app/contract_index_test.go`, the port of `ContractIndexTest`) also checks that every registered route
  has an http fixture in `contract/index.json` and that the index names exactly the fixture
  files present.

### Wave 1: features (10 agents in parallel)

Each unit: port its stores, services, jobs, handlers and its `<F>Statistics` + `UsageSource` (admin composes them in wave 2); implement its `internal/ports` file; consume other ports through fakes; port its PG, unit and security tests and its golden handler tests. Read: its Kotlin dirs, its tests, its `docs/contracts`/`docs/ops` pages, its fixtures.

| Unit | Scope | Provides ports to | Consumes | Kt main | Est. Go | Size | Reads |
|---|---|---|---|---|---|---|---|
| U1 users+social | `feature/users` except `AccountDeletionService`, `feature/social` | everyone (`UserIdentity`, `Users`, `Privacy`, `Profiles`, `Roles`), schedule, sport, users (`Friends`) | moderation, push, connections, clients | 1,934 | 2.5k | L | `privacy.md`, `friendships.md`, ADR 0004-0006 |
| U2 devices and clients | `feature/push`, `feature/app`, `feature/clients`, `feature/activity` | social, sport, moderation, connections, users, admin | users, connections (last seen) | 2,254 | 2.8k | M | `notifications.md`, `app-version.md`, `clients.md`, ADR 0007, 0040 |
| U3 credentials+schedule | `feature/credentials` (+ Go MyITMO/ITMO.ID client for the 5 calls), `feature/schedule` | sport, reviews (`MyItmo`, `CredentialStore`, `TeacherLessons`), links (`FlowMembership`) | users, social | 1,509 | 2.3k | M | `docs/ops/service-credentials.md`, `schedule.md`, `my-itmo-api` 2.5.1 sources |
| U4 sport catalog | `sport` catalog refresh (J1, J2, J3), lessons, sections, teachers, slots, buildings, bookings, update logs and their retention (J6), `SportController` -> `internal/feature/sport/catalog` | U5 (`SportLessons`), reviews (`SportCoaches`), admin | credentials, push, U5 (`SportQueueRuns`, `SportQueueEntries`) | ~1,700 | 2.1k | L | `sport-automation.md` (catalog), `database.md` (retention) |
| U5 sport automation | auto/free queues, sections and occurrences, queue rules and order, transitions, notifications, attempts, expiry (J4, J5) and attempt retention (J7), the sport statistics, 4 controllers -> `internal/feature/sport/queue` | U4 (`SportQueueRuns`, `SportQueueEntries`), admin | U4 (`SportLessons`), push, connections, app, users, social | ~2,850 | 3.6k | XL | `sport-automation.md`, ADR 0037 |
| U6 links+sheets | `feature/links`, `feature/sheets` | moderation (target impl), reviews (`FlowLinks`), admin | moderation, reviews ISU, schedule, users | 2,867 | 3.5k | L | `subject-links.md`, `sheet-rules.md`, `docs/ops/sheet-rules.md`, ADR 0038 |
| U7 moderation | `feature/moderation` + the moderator part of `AdminModerationService` | links, reviews, users, admin (`Moderation`, `Reports`, `Restrictions`, target SPI) | users, push, reviews names | 2,110 (+195) | 2.8k | L | `docs/ops/moderation.md`, `subject-links.md` (moderation), ADR 0008 |
| U8 reviews own | own reviews, revisions, votes, flows, external review reads and votes, views, moderation target, controller -> `internal/feature/reviews` | moderation, admin | U9, moderation, links, schedule, sport, users | ~1,900 | 2.4k | L | `teacher-reviews.md`, ADR 0010, 0011 |
| U9 reviews integrations | ISU client and cache, verification, Reviews sync, Gemini summaries -> `internal/feature/reviews/{isu,sync,summary}` | U8, links (`IsuFlowMembers`, `IsuVerificationKick`), credentials (`CredentialReplacedListener`), admin | credentials, schedule, sport, links (`FlowLinkIsuQueue`) | ~2,600 | 3.2k | XL | `docs/ops/isu-verification.md`, `reviews-sync.md`, `ai-summaries.md` |
| U10 connections | `feature/connections` | auth (`ConnectionResolver`, `ClientSessions`), social, sport, activity, admin | push, users, clients | 3,382 | 4.2k | XL | `connections.md` (641 lines) |

Dependency order (who must land first for real wiring; compile-time needs only ports):
U2, U3 -> U1 -> U10 -> U7 -> U4 -> U9 -> U6, U8 -> U5. Start the XL units (U5, U9,
U10) first; they set the critical path.

Conventions every unit follows:

- Module: `module.go` keeps the shape of the stub. `Deps` holds the platform pieces and the consumed ports as
  fields of the `internal/ports` interface types; what the module provides is exported accessors on it. Inside its
  directory a feature is free: sub-packages, files and names are the unit's choice.
- Wiring: a unit edits only its own `internal/app/wire_<module>.go`. It publishes what the module provides with
  `provide[T]` and takes what it consumes with `provided[T]` (`internal/app/provide.go`). A consumer built before
  its provider gets nil; those pairs, and the stand-ins for a module that is switched off, are bound by W3. A
  module never calls a port while it is being built.
- Routes: a route must be an operation of `docs/openapi.json` and have an http fixture in the contract index.
- Tests: handler, golden and security tests serve the module with `internal/testkit/apitest` (the real security
  chain over the fakes); PostgreSQL tests use `pgtest.New`. A fake of another feature's port lives in the
  consumer's own `_test.go` files; `internal/testkit/fakes/<provider>.go` belongs to the provider's unit.
- Shared files: a new dependency in `go.mod`, a method added to another unit's ports file and any edit of the
  skeleton (`internal/platform`, `internal/app` outside the own wire files, `internal/testkit`) are reported to the
  coordinator with the reason, never made silently.

Wave 1 is merged. What it left for wave 2 (W3 unless said otherwise):

- Late binding. A consumer built before its provider looks the port up at the call (the `late...` types in the wire
  files, `lookupLate[T]` and `errPortUnbound` in `internal/app`). That works in a complete process; a provider that
  is switched off still needs a stand-in per port (for example the sport catalog logs an error on every J2 and J3
  run while sport automation is off). `lookupLate` belongs in `provide.go` next to `errPortUnbound`.
- Bindings by call: `isu.Module.Bind(reviews verification queue, links ISU queue)` and
  `summary.Module.Bind(summary candidates)`, both providers being built after their consumer.
- Feature usage rows: `UsageSources()` (or `Usage()`) on the modules of schedule, sport automation, connections,
  users, social, reviews, links and moderation have no registry yet; W2 composes them.
- The long-poll of client events takes `connections.Deps.Interrupts`, a channel closed on shutdown or on losing the
  lease; `internal/app` does not supply it yet, so a parked poll can outlive the 20 s drain.
- `DELETE /api/users/me` and its fixture come with account deletion.
- Not verified in wave 1 because each unit ran against fakes of the others: a stale web cookie on
  `/api/moderation` answering `reauth_required`; the consent route of the connections security test; the whole
  process end to end (the startup test).
- Small clean-ups: reviews applies the target state rule locally instead of `ports.TargetState.After`; moderation
  duplicates the admin search and page validation; the shutdown does not wait for friendship pushes in flight
  (`users.Service.WaitNotices` exists for it).

Wave 2 (W3) closed these: an off module is still built and its read ports stay real, and the ports that would do
its work (pushes, agent events, My ITMO calls, ISU kicks, queue runs) are stand-ins (`internal/app/standins.go`);
`TestEachModuleOff` switches each of the 19 modules off in turn and runs every remaining route sample and job.
Ports are published after their module is built, so a consumer built before its provider binds late or by call
(`afterBuild`). The interrupts channel is closed on shutdown and on losing the lease and reopened on becoming
active again. The shutdown waits for friendship pushes in flight within the drain. `TestStartupEndToEnd` runs
the whole process against fakes of every outside system. No "on becoming active" hook was needed: the ISU job
runs 1 min after the start and every 5 min, and the catalog has its own `sport.startup` job per term.

### Wave 2: composition (3 agents in parallel after wave 1 merges)

| Unit | Scope | Kt main | Est. Go | Size | Reads |
|---|---|---|---|---|---|
| W1 admin ops | `/api/admin/{users,friends,system,moderation,reviews,connection-clients}` (34 routes) over ports | ~2,000 | 2.4k | L | `admin.md`, admin fixtures |
| W2 admin stats | `/api/admin/{stats,dashboard,audit}` (7 routes), composing each feature's statistics | ~1,000 | 1.3k | M | `admin.md#statistics`, `server-statistics.md` |
| W3 deletion and integration | `AccountDeletionService` + `docs/ops/account-deletion.sql` test; real wiring in `internal/app`; startup test with fake upstreams (like `BackendStartupTest`); route-set and index tests green; Kotlin/Go migration cross-check | 316 | 1k | M | `docs/ops/account-deletion.md`, `docs/ops/deployment.md` |

Layout of wave 2, fixed before the units start:

- Admin is one module in two halves, each a package of its own with `Deps`, `New` and `Routes`:
  `internal/feature/admin/ops` (W1, wiring `internal/app/wire_admin_ops.go`) and `internal/feature/admin/stats`
  (W2, package `adminstats`, wiring `internal/app/wire_admin_stats.go`). `internal/feature/admin/module.go`
  composes them and `internal/feature/admin/page` holds the paging both use; neither half imports the other.
- Feature-use rows: every wire file registers its module's `stats.UsageSource` values with `addUsage`; W2 reads the
  list through `adminstats.Deps.Usage` (`internal/app/provide.go`).
- W3 owns `internal/app` outside the two admin wire files, `cmd/backend`, and the users side of account deletion.
- W4, the image and the single host: a Dockerfile for the Go binary next to the Kotlin one, a compose file with the
  bundled PostgreSQL and a commented `.env.example`. The Kotlin image, `deliver.yml` and `release.yml` stay as they
  are until the cut-over.

Wave 3 (after the port, not tonight): replay recorded traffic against Kotlin and
Go on copies of one database snapshot and diff the bodies, then switch the image
in `deploy/compose.yaml`.
