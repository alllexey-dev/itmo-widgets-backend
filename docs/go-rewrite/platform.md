# Platform and wire behavior (Go rewrite reference)

What every Go module must reproduce regardless of feature. Source paths are relative to
`src/main/kotlin/dev/alllexey/itmowidgets/backend/` (`P/` = `platform/`, `F/` = `feature/`); test paths to
`src/test/kotlin/dev/alllexey/itmowidgets/backend/`. Both are paths of the tag `v1.23.1`, the last Kotlin release:
the tree holds no Kotlin since the port. "Live" marks behavior confirmed against production
(`https://widgets.alllexey.dev`, 2026-12-09) with anonymous read-only requests. "Unpinned" marks a Jackson or library
default that no test in this repo pins: verify before relying on it.

Golden fixtures (`contract/`) are the acceptance test. Their comparison is semantic
(`contract/README.md`, "Comparison"): key order ignored, ISO date-times equal by instant and offset, everything else
exact (integral vs floating numbers, `08:20` vs `08:20:00`).

## 1. JSON serialization

Stack: Spring Boot 4 auto-configured Jackson 3 (`tools.jackson`) + `jackson-module-kotlin` (`build.gradle.kts:42`).
The only customization is `P/config/JacksonConfig.kt:17-19`. No `spring.jackson.*` property is set
(`src/main/resources/application.properties`).

### Output

| Aspect | Behavior | Source / evidence |
|---|---|---|
| Nulls | Written as `null` (inclusion ALWAYS). A nullable response field is always present | every fixture; `docs/contracts/compatibility.md` ("Backend writes nulls") |
| `NON_NULL` exceptions | `PairingPreview.protocol`, `.app`, `.grants` are omitted when null | `F/connections/web/PairingModels.kt:91-93` |
| FCM envelope | Separate mapper: value and content `NON_NULL` (nulls omitted, also inside maps/lists) | `F/push/service/FcmService.kt:22-24` |
| Passthrough JSON | `JsonNode` fields re-serialized from stored JSON: `ClientEvent.payload` (stored FCM payload, nulls already omitted), `SheetRuleResponse.rule` | `F/connections/web/ConnectionModels.kt:79-87`, `F/sheets/web/SheetRuleModels.kt:19`, `F/connections/web/ClientController.kt:75` |
| Key order | Kotlin constructor order (not alphabetical); an enum-keyed map (`Enum.entries.associateWith`, a LinkedHashMap) in enum declaration order (jsonx: a key type with `EnumValues`). Not part of the contract | fixtures, e.g. `errors/*.json` (`success, data, error`; `message, code`) |
| Property names | Kotlin names verbatim; `isX` Boolean properties keep the `is` prefix (`isCancelled`, `isMine`) | `F/sport/web/SportQueueModels.kt:54`, `F/links/web/SubjectLinkModels.kt:37`; fixtures `sport/userSportBookings.json` |
| `Unit` data | `"data": {}` | `http/client/revokeClientSelf.json`; `ApiResponse<Unit>` routes |
| Lists | Empty list is `[]`, never `null` (Kotlin non-null lists) | fixtures |
| `Instant` | ISO-8601 UTC with `Z`, `Instant.toString` (ISO_INSTANT) semantics: seconds always, fraction 0, 3, 6 or 9 digits (`.120Z`, `.123456Z`) | 313 `...T..:..:..Z` values in fixtures; PostgreSQL gives microseconds |
| `OffsetDateTime` | ISO_OFFSET_DATE_TIME: keeps the value's own offset, `Z` for +00:00, seconds always, fraction with trailing zeros stripped | `"2026-09-30T10:00:00+03:00"` in `http/sport-auto-sign/*.json`; `"createdAt": "...Z"` elsewhere |
| Offset source | Values read from the database are `Z`: Hibernate reads an entity's `OffsetDateTime` in UTC (`hibernate.jdbc.time_zone=UTC`), so sport lesson `start`/`end` are `Z` on the wire although the upstream sends `+03:00` (`F/sport/web/SportQueueModels.kt:29-30`; seen on the replay stand; the `+03:00` of `http/sport-auto-sign/*.json` comes from mocked samples). `Instant.atOffset(UTC)` is `Z` (`F/sport/service/SportAutoSignService.kt:255`); `OffsetDateTime.now(clock)` is `+03:00` (`nextAvailableAt` with a free slot, `FriendshipEventPayload.occurredAt`) | replay stand; fixtures |
| `LocalDate` | `2026-10-05` | fixtures |
| `LocalTime` | `08:20:00` (seconds always, fraction only when non-zero) | `http/schedule/*.json` |
| Strings that look like time | Some fields are plain strings: `timeStart: "08:20"` (admin sport stats), `birthday: "02-29"` (`F/users/web/UserData.kt:19`) | fixtures |
| Enums | Constant name (`OUTGOING`, `FRIENDS`) unless `@JsonValue`: `ErrorCode` (`P/error/ErrorCode.kt:9`), `ClientType` `agent/mcp/web/app`, `ItmoStatus` `ok/closed/none` (`F/connections/model/ClientType.kt:11,27`), `ConnectionScope` `sport`, `friends:read`, ... (`F/connections/model/ConnectionScope.kt:10`), `ClientDeployment`, `ClientAuth`, `ClientStatus` (`F/connections/model/ConnectionClient.kt:7,18,28`) | fixtures |
| Numbers | All wire numbers are Kotlin `Int`/`Long` (JSON integers). No `Double`/`Float`/`BigDecimal` in any `web` model; floats appear only inside passthrough `JsonNode` (`"value": 0.5` in `http/sheets/sheetRule.json`) | grep of `F/*/web` |
| UUID | Lowercase canonical 36 chars | fixtures |
| Polymorphism | `ModerationCaseTarget`: Jackson type id property `targetType` (`SUBJECT_RESOURCE`, `TEACHER_REVIEW`), written as the first key. Sport entries/queues: plain `type` property (`free`, `auto`), no `@JsonTypeInfo` | `F/moderation/web/ModerationCaseTarget.kt:17-21`; `F/sport/web/SportQueueModels.kt:38-50` |
| Ignored getters | `FcmPayload.getType()` never serialized into the payload | `F/push/web/FcmModels.kt:8-11` |
| Formatting | Compact, raw UTF-8 (Cyrillic unescaped), no HTML escaping, no trailing newline | Live (`/api/app/version-info`) |
| Content-Type | Controller responses: `application/json`. Errors written by filters / entry point: `application/json;charset=UTF-8` | `P/security/ApiErrorWriter.kt:11-15`; Live (200 vs 401) |

### Input

| Aspect | Behavior | Source / evidence |
|---|---|---|
| Unknown fields | Ignored | `platform/BackendStartupTest.kt:270` (oversized body with an unknown `padding` key reads fine under the cap) |
| Content after the JSON value | Ignored (`FAIL_ON_TRAILING_TOKENS` off) | `P/config/JacksonConfig.kt:18`; `platform/config/JacksonConfigTest.kt:19-26` |
| `null` for a JVM primitive (`Int`, `Long`, `Boolean`) | Reads as `0`/`false` (not the Kotlin default) | `P/config/JacksonConfig.kt:18`; `JacksonConfigTest.kt:28-35` (`LessonSyncRequest.typeId: Int`, `F/schedule/web/LessonSyncRequest.kt:17`) |
| Absent field | Kotlin default parameter value; absent non-null field without default -> 400 `invalid_request` | kotlin module; request fixtures are Gson output with nulls omitted (`contract/README.md`) |
| `null` for non-null reference type (`String`, `List`, enum) | 400 `invalid_request` "Invalid request body" | kotlin module (unpinned) |
| Key matching | Case-sensitive; duplicate keys: last wins | Jackson default (unpinned) |
| Enums | Exact constant name (or `@JsonValue` wire string), case-sensitive; unknown -> 400 `invalid_request`. Numeric ordinals are accepted by default; `SharingVisibility`, `LinkCategory`, `LinkVisibility` refuse non-strings via delegating creators. Go refuses ordinals for every enum ([Go differences](#go-differences)) | `F/users/model/SharingVisibility.kt:13-21` (comment "Jackson normally accepts enum ordinals"), `F/links/model/SubjectLinkEntity.kt:26-50` |
| UUID | Jackson's `UUID` reader: `UUID.fromString` leniency (groups shorter than 8-4-4-4-12) and 24-character base64 of the 16 bytes. Go reads only the canonical form ([Go differences](#go-differences)) | Jackson default (unpinned) |
| Booleans | Default coercion accepts numbers/strings (unpinned); `StrictBooleanDeserializer` accepts only `true`/`false` on `SaveTeacherReviewRequest.anonymous` and an admin reviews field | `F/reviews/web/TeacherReviewModels.kt:96,135-142`, `F/admin/web/AdminReviewsModels.kt:94` |
| Scalar coercion | Jackson defaults (unpinned): `"123"` -> 123, `1.5` -> 1 for ints | - |
| `OffsetDateTime` in | ISO with or without seconds (`"2026-11-04T07:00Z"`, Gson writes `OffsetDateTime.toString()`); offset normalized to UTC (`ADJUST_DATES_TO_CONTEXT_TIME_ZONE`, context zone UTC; unpinned) | `requests/SportSectionOccurrenceRequest.json`, `requests/SportAttemptReportRequestAndroid.json` |
| `LocalTime` in | `"08:20"` and `"08:20:00"` | `requests/LessonSyncRequest.json` |
| `UserLookupRequest` | Custom deserializer: `isus` must be an array of at most 50 positive ints, else 400 `invalid_request_data` "Lookup requires at most 50 positive ISUs" (the exception escapes Jackson unwrapped) | `F/users/web/UserLookupRequest.kt:10-33` |
| Bare list body | `POST /api/sport/sign/sync` takes a bare `List<Long>` | `requests/SportLessonIds.json` |
| Request Content-Type | `@RequestBody` needs `application/json` (or `+json`); otherwise 415 `invalid_request` "Request could not be handled". An empty body without `Content-Type` was 400 "Invalid request body"; Go answers 415 for it ([Go differences](#go-differences)) | `P/error/GlobalExceptionHandler.kt:95-100` |
| Bean validation | None: no `@Valid`/`@Validated`/`@field:` constraints in main code, so `validation_error` is unreachable today | grep |

## 2. Envelope and error model

`P/error/ApiResponse.kt:6-16`:

```json
{"success":true,"data":<T>,"error":null}
{"success":false,"data":null,"error":{"message":"<text>","code":"<ErrorCode.wire>"}}
```

- Every route answers the envelope except `GET /api/pair/jwks`: a bare JWKS `{"keys":[...]}` with
  `Cache-Control: public, max-age=3600` (`F/connections/web/PairingController.kt:58-60`; Live).
- Success is 200 except 202 for a pending pairing claim (`PairingController.kt:33`) and a queued sheet rule
  (`F/sheets/web/SheetRuleController.kt:25-32`). `ApiResponse<String>` routes return human strings as `data`
  (e.g. `"Device unregistered successfully."`); port them verbatim.
- `error.code` values: `P/error/ErrorCode.kt:9-69`; table with statuses in `docs/contracts/compatibility.md#error-codes`.
  Released Android distinguishes errors only by HTTP status and `restricted`; Web and the shared client read codes.

### ServiceException subclasses (`P/error/ServiceExceptions.kt:5-27`) -> `GlobalExceptionHandler`

The message is the one passed at the throw site (part of the module's behavior); the fallback text is used only for a
null message (never happens: the constructors take non-null).

| Exception | Status | code | Fallback message | Handler line |
|---|---|---|---|---|
| `RestrictedException(capability, expiresAt, msg)` | 403 | `restricted` | Action restricted by moderation | `GlobalExceptionHandler.kt:16-18` |
| `NotFoundException` | 404 | `not_found` | Resource not found | `:20-22` |
| `PermissionDeniedException` | 403 | `permission_denied` | Access denied | `:24-26` |
| `RecentSignInRequiredException` | 403 | `recent_sign_in_required` | Sign in again | `:28-30` |
| `BusinessRuleException` | 409 | `business_rule_violation` | Conflict with business rules | `:32-34` |
| `UpdateRequiredException` | 409 | `update_required` | Update the app | `:36-38` |
| `IdentityUnavailableException` | 409 | `identity_unavailable` | Identity is not available | `:40-42` |
| `InvalidClientException` | 401 | `invalid_client` | Client authentication failed | `:44-46` |
| `TooManyRequestsException` | 429 | `rate_limited` | Too many requests | `:48-50` |
| `InvalidRequestDataException` | 400 | `invalid_request_data` | Invalid data provided | `:52-54` |

`RestrictedException.capability`/`expiresAt` are NOT written to the body: only `message` and `code`.

### Framework and other exceptions

| Trigger | Status | code | Message (fixed) | Source |
|---|---|---|---|---|
| Unreadable/missing body, bad JSON, wrong type, unknown enum, missing non-null field | 400 | `invalid_request` | Invalid request body | `GlobalExceptionHandler.kt:56-58` |
| Path/query param type mismatch (bad UUID/number/enum in path or query) | 400 | `invalid_request` | Invalid request parameter | `:60-62`; Live (`?platform=XYZ`) |
| `MethodArgumentNotValidException` (unreachable today) | 400 | `validation_error` | Invalid request fields | `:64-66` |
| Spring/JNDI `AuthenticationException` thrown in a controller | 401 | `unauthorized` | Authentication failed | `:68-73` |
| `AccessDeniedException` thrown in a controller (e.g. connection-only route with a bearer, `ClientController.kt:82-83`) | 403 | `access_denied` | Access denied | `:75-77` |
| `DataIntegrityViolationException`, SQLSTATE `23505` on an expected constraint | 409 | `conflict` | Resource already exists | `:79-87`, `P/error/SafeDiagnostics.kt:17-27` |
| Same, any other cause | 500 | `internal_server_error` | An internal server error occurred | `:85` |
| Any framework `ErrorResponse` with 4xx: unknown route (authenticated), 405, 415, missing required param, ... | same status | `not_found` if 404 else `invalid_request` | Request could not be handled | `:95-100`; Live (404 `/api/app/nope`, 405 `POST /api/app/version-info`) |
| Anything else (incl. 5xx `ErrorResponse` such as the 60 s `DeferredResult` timeout of `GET /api/client/events`) | 500 | `internal_server_error` | An internal server error occurred | `:89-103`; `ClientController.kt:66-72,86` |

- 405 carries no `Allow` header (the handler drops the exception's headers; Live). Go sends `Allow` with the
  path's methods, the same list as its OPTIONS answer ([Go differences](#go-differences)).
- Expected unique constraints (`SafeDiagnostics.kt:17-22`): `uq_auto_sign_not_cancelled`, `uq_free_sign_not_cancelled`,
  `uq_devices_fcm_token`, `uq_friendships_pair`, `uq_users_isu`, `uq_subject_link_revisions_pending`,
  `uq_subject_link_revisions_number`, `uq_moderation_reports_reporter`, `uq_moderation_cases_open`.
- `SafeDiagnostics.describe` (`:29-39`): `<SimpleClassName>[ sqlState=<5 chars [A-Z0-9]>][ constraint=<expected name>]`,
  cause chain walked up to 10 deep. Log-only: no exception text, SQL or value ever reaches a response body.

### Errors written outside controllers (filters, entry point)

| Situation | Status | code | Message | Extra header | Source |
|---|---|---|---|---|---|
| Protected route, no valid credential | 401 | `unauthorized` | Authentication required | `WWW-Authenticate: Bearer` | `P/security/UnauthorizedEntryPoint.kt:16-20` |
| Cookie (web) connection on `/api/admin[/**]` or `/api/moderation[/**]`, approval older than `admin-max-age` (7d) | 401 | `reauth_required` | Confirm this browser on the phone again to use admin routes | `WWW-Authenticate: Bearer` | `P/security/ConnectionAuthFilter.kt:88-96` |
| Cookie request, method not GET/HEAD, `X-Web-Request` != `1` | 403 | `csrf` | X-Web-Request: 1 header required | - | `ConnectionAuthFilter.kt:97-104` |
| Connection's client type off for the user/globally | 403 | `permission_denied` | This kind of client is turned off for this account | - | `:109-114` |
| Connection route/scope not allowed | 403 | `access_denied` | Access denied | - | `:116-121` |
| Agent/MCP over its rate limit | 429 | `rate_limited` | Too many requests | - | `:123-128` |
| Connection lookup threw | 500 | `internal_server_error` | An internal server error occurred | - | `:75-85`; Go also for a failed `decide` ([Go differences](#go-differences)) |
| ITMO.ID token of a connected client's own session | 403 | `client_session` | This ITMO.ID session belongs to a connected client; call with its connection token | - | `P/security/JwtAuthFilter.kt:55-64` |
| ITMO.ID token of a user who has not enrolled | 403 | `not_enrolled` | Turn the ITMO.Widgets services on in the app first | - | `JwtAuthFilter.kt:66-77` |
| User lookup for a verified token threw | 500 | `internal_server_error` | An internal server error occurred | - | `JwtAuthFilter.kt:79-87` |
| Declared `Content-Length` > 2 MiB (any path, before auth) | 413 | `invalid_request` | Request body too large | - | `P/http/RequestBodyLimitFilter.kt:31-36` |
| Chunked body read past 2 MiB | 400 | `invalid_request` | Invalid request body (via JSON read failure) | - | `RequestBodyLimitFilter.kt:61-64`; `BackendStartupTest.kt:264-286` |

### Golden error bodies (`contract/errors/`, recorded by `contract/ErrorContractTest.kt`)

`unauthorized.json` (401):

```json
{
  "success": false,
  "data": null,
  "error": {
    "message": "Authentication required",
    "code": "unauthorized"
  }
}
```

`reauth_required.json` (401):

```json
{
  "success": false,
  "data": null,
  "error": {
    "message": "Confirm this browser on the phone again to use admin routes",
    "code": "reauth_required"
  }
}
```

`not_enrolled.json` (403):

```json
{
  "success": false,
  "data": null,
  "error": {
    "message": "Turn the ITMO.Widgets services on in the app first",
    "code": "not_enrolled"
  }
}
```

`client_session.json` (403):

```json
{
  "success": false,
  "data": null,
  "error": {
    "message": "This ITMO.ID session belongs to a connected client; call with its connection token",
    "code": "client_session"
  }
}
```

On the wire these are compact (Live): `{"success":false,"data":null,"error":{"message":"Authentication required","code":"unauthorized"}}`.

### Unknown routes (security runs before routing)

| Caller | Unknown `/api/...` route | Source |
|---|---|---|
| Anonymous, path under `/api/app/**` | 404 `not_found` "Request could not be handled" | Live (`/api/app/nope`) |
| Anonymous, any other path | 401 `unauthorized` (entry point) | `SecurityConfig.kt:37`; Live (`/api/nope`) |
| Enrolled ITMO.ID bearer | 404 `not_found` | `platform/error/GlobalExceptionHandlerTest.kt:202` |
| Not-enrolled bearer | 403 `not_enrolled` (except `/api/app/`) | `JwtAuthFilter.kt:66-77` |
| Web connection (`user` scope) | 404 | `F/connections/service/ConnectionRoutePolicy.kt:71-74` |
| Agent/MCP connection | 403 `access_denied` | `ConnectionRoutePolicy.kt:67-74` |

## 3. Authentication and authorization

### Credential resolution per request

1. `ConnectionAuthFilter` (`P/security/ConnectionAuthFilter.kt:68-132`):
   - Token = `Authorization` value starting exactly with `Bearer iwc_` (`:144-145`), else the `iw_client` cookie, read
     only when there is no `Authorization` header at all (`:71`).
   - Skipped entirely (no credential used) for paths equal to or under `/api/pair/challenges` and `/api/pair/jwks`
     (`:74,140`). Path = `requestURI` minus context path (raw, not URL-decoded).
   - `resolve` (`F/connections/service/ConnectionAuthService.kt:33-57`): token must be `iwc_` + 43 chars
     `[A-Za-z0-9_-]` (`F/connections/service/ConnectionTokens.kt:12,17`); lookup by lowercase hex SHA-256 of the full
     token string including `iwc_` (`ConnectionAuthService.kt:40`, `ConnectionTokens.kt:19-20`). A web connection idle
     longer than `web-idle` (30d, from `lastUsedAt ?: approvedAt`) is revoked on this request and treated as unknown
     (`:42-46`). `last_used_at` is touched at most every 5 min (`:47,76`). `freshForAdmin = approvedAt + admin-max-age > now`.
   - Unknown token -> request stays anonymous (protected route -> 401).
   - Cookie only: reauth check first (`:88-96`), then CSRF (`:97-104`). So a stale cookie POST to `/api/admin` gets 401
     `reauth_required`, not 403 `csrf`.
   - `decide` (`ConnectionAuthService.kt:59-68`): route lookup -> if not `selfRevoke` and client type disabled ->
     `DISABLED` (403 `permission_denied`, checked BEFORE the route check) -> no route -> `DENIED` (403 `access_denied`)
     -> web: allowed without rate limit -> agent/MCP: rate limiter (429).
2. `JwtAuthFilter` (`P/security/JwtAuthFilter.kt:47-91`):
   - Token = `Authorization` starting exactly with `Bearer ` (case-sensitive) and not `Bearer iwc_` (`:115-125`).
   - Verification failure of any kind -> anonymous, one WARN line (`:94-108`).
   - Verified but no `isu` claim -> anonymous (`:49`).
   - `sid` belongs to a connection's ITMO session (`isClientSession`, `ConnectionAuthService.kt:70-71`) -> 403
     `client_session`, or anonymous when the path starts with `/api/app/` (`:55-64,129`).
   - Enrolled user -> authenticated. Not enrolled: `PUT /api/users/me/consent` and `POST /api/device/register-device`
     (exact method + path, `:132`) create/resolve the user; `/api/app/` -> anonymous; anything else (including
     `/api/pair/**`) -> 403 `not_enrolled`.
3. Spring authorization (`P/security/SecurityConfig.kt:23-46`).

### ITMO.ID JWT verification (`P/security/ItmoJwtVerifier.kt`, `P/security/ItmoClientPolicy.kt`)

| Check | Value | Source |
|---|---|---|
| JWKS URL | `https://id.itmo.ru/auth/realms/itmo/protocol/openid-connect/certs` | `application.properties` `id.itmo.jwks-url` |
| Key | by header `kid`; must be RSA | `ItmoJwtVerifier.kt:55-58` |
| Algorithm | RS256 only (header `alg` must match) | `:59` (auth0 java-jwt) |
| Issuer | `https://id.itmo.ru/auth/realms/itmo` exact | `:61`, `id.itmo.issuer` |
| Clock skew | 60 s leeway on `exp`, `nbf`, `iat` | `:62` |
| Audience | not checked | - |
| Token type | payload claim `typ` equals `Bearer`, case-insensitive (rejects ID tokens, missing `typ`) | `:42-46`; `BackendStartupTest.kt:241-261` |
| Client | `azp` in `id.itmo.allowed-clients` = `student-personal-cabinet`; mode `enforce` (prod) rejects others and missing `azp`; `log` accepts all | `ItmoClientPolicy.kt:19-33`; `application.properties` |
| JWKS cache | up to 10 keys for 7 days; library defaults (unpinned): fetch rate limit 10/min, no explicit HTTP timeouts. Go: 10 fetches in any sliding 60 s, a 10 s fetch timeout, unpadded base64url key values only ([Go differences](#go-differences)) | `ItmoJwtVerifier.kt:31-35` (jwks-rsa `JwkProviderBuilder`) |
| JWKS unreachable / unknown `kid` | anonymous (401 on protected routes) | `platform/security/JwtAuthFilterTest.kt:83` |
| Claims used | `isu` (int), `sid`, `auth_time` (epoch s), `azp`, `typ`. Go reads `isu` and `auth_time` only as JSON integers, `isu` within 32 bits ([Go differences](#go-differences)) | `ItmoJwtVerifier.kt:72-77`, `JwtAuthFilter.kt:53,89` |
| `azp` metrics | per-client counters, logged hourly (cron `0 0 * * * *`, Europe/Moscow), max 32 labels, label <= 64 chars, `(none)`/`(other)` | `ItmoClientPolicy.kt:35-62` |

### Principal and roles

- ITMO.ID: `BearerAuthentication` (extends `UsernamePasswordAuthenticationToken`) whose principal name is the user UUID,
  plus `authTime` (`P/security/RecentSignIn.kt:11-13`, `P/security/UserDetailsServiceImpl.kt:28-31`).
- Connection: `ConnectionAuthentication{userId, connectionId, client (wire), connectionName, scopes (wire), approvedAt,
  freshForAdmin}`, principal = user UUID string (`ConnectionAuthFilter.kt:27-43`). Not a `UsernamePasswordAuthenticationToken`.
- No Spring authorities, no method security. Roles `MODERATOR`, `ADMIN` (`F/users/model/UserRoleEntity.kt:7`) live in
  `user_roles` and are checked in services: `AdminAccess.requireModerator` (MODERATOR or ADMIN) / `requireAdmin` -> 403
  `permission_denied` "Moderator role required" / "Admin role required" (`F/admin/service/AdminAccess.kt:14-22`).
- Recent sign-in: `requireSignedInWithin(maxAge)` uses bearer `auth_time` or connection `approvedAt`; missing or older ->
  403 `recent_sign_in_required` "Sign in again right before this action" (`RecentSignIn.kt:19-27`); used by
  `DELETE /api/users/me` with `itmowidgets.account.recent-auth` = 10m.

### `SecurityConfig` rules (`P/security/SecurityConfig.kt:24-45`)

| Matcher | Rule |
|---|---|
| dispatcher types ASYNC, ERROR | permitAll |
| `/api/app/**` | permitAll |
| `POST /api/pair/challenges` | permitAll |
| `POST /api/pair/challenges/*/claim` | permitAll |
| `GET /api/pair/jwks` | permitAll |
| anything else (including non-`/api` paths and unknown routes) | authenticated (any credential) |

- CSRF: Spring CSRF disabled (`:25`); the cookie credential uses `X-Web-Request: 1` instead.
- CORS: none configured (no `CorsConfiguration`, no `@CrossOrigin`): no CORS headers; `OPTIONS` on a protected route
  anonymously -> 401; on `/api/app/**` -> 200, `Allow: GET,HEAD,OPTIONS`, empty body (Live).
- Sessions: STATELESS, no session cookie (`:39`).
- Permitted routes still run both auth filters: a connection token on `/api/app/**` passes `decide` (route
  `GET /api/app/.+`, any client), so a disabled client gets 403 there.

### `iw_client` cookie (`P/security/ConnectionAuthFilter.kt:150-164`)

Spring `ResponseCookie.toString()`:

- Issue (web pairing claim, `F/connections/web/PairingController.kt:43-53`):
  `iw_client=<iwc_token>; Path=/api; Max-Age=34560000; Expires=<RFC 1123 GMT date, now+400d>; Secure; HttpOnly; SameSite=Strict`
- Clear (`DELETE /api/client/self`, `F/connections/web/ClientController.kt:39-42`):
  `iw_client=; Path=/api; Max-Age=0; Expires=Thu, 01 Jan 1970 00:00:00 GMT; Secure; HttpOnly; SameSite=Strict`
- No `Domain`. A web connection's claim response omits `token` (`PairingController.kt:44-46`).

### `ConnectionRoutePolicy` (`F/connections/service/ConnectionRoutePolicy.kt`)

First matching row wins (method exact, path regex full match, client allowed, scope null or held). `ID` = `[0-9]+`,
`ANY` = `[^/]+`.

| Method | Path regex | Scope | Clients | Notes |
|---|---|---|---|---|
| GET | `/api/client/me` | - | all | |
| DELETE | `/api/client/self` | - | all | `selfRevoke`: works with the client type disabled |
| POST | `/api/client/pair/renew` | - | all | |
| PUT | `/api/client/status` | - | agent, mcp | |
| GET | `/api/client/events` | - | agent | `events`: 120/min limiter |
| GET | `/api/app/.+` | - | all | |
| GET | `/api/sport/(auto\|free)-sign/entry/my` | `sport` | all | |
| POST | `/api/sport/(auto\|free)-sign/lesson/ID/(mark-satisfied\|cancel)` | `sport` | all | |
| POST | `/api/sport/sign/sync` | `sport` | all | |
| GET | `/api/friends` | `friends:read` | all | |
| POST | `/api/schedule/lessons/sync` | `schedule:write` | all | |
| GET | `/api/teachers/ID/reviews` | `reviews:read` | all | |
| GET | `/api/teachers/summary-levels` | `reviews:read` | all | |
| GET | `/api/subjects/ANY/links` | `links:read` | all | |
| GET | `/api/sport/auto-sign/limits` | `sport:queue` | all | |
| POST | `/api/sport/(auto\|free)-sign/entry/create` | `sport:queue` | all | |
| GET | `/api/sport/(auto\|free)-sign/entry/my` | `sport:queue` | all | |
| POST | `/api/sport/(auto\|free)-sign/entry/ID/cancel` | `sport:queue` | all | |

Fallback (`:64,71-74`): scope `user` (the web) reaches any other method/path except paths starting `/api/client/` and the
phone-only list (`:54-62`): any method `/api/users/me/pair/.*`, `PUT /api/users/me/consent`, `PUT /api/users/me/id-token`,
any method `/api/device/.*`, `POST /api/users/me/connections/ANY/itmo-ended`, `POST .../itmo-closed`,
`POST /api/sport/attempts/report`. Clients: `ClientType` `agent`, `mcp`, `web`, `app` (`F/connections/model/ClientType.kt:11-16`).

### Credential status summary

| Situation | Answer |
|---|---|
| No credential, protected route | 401 `unauthorized` + `WWW-Authenticate: Bearer` |
| Malformed/expired/bad-signature/wrong-issuer/wrong-azp/ID-token bearer | 401 `unauthorized` (anonymous) |
| Unknown, revoked or idle-expired `iwc_` token or cookie | 401 `unauthorized` (anonymous) |
| `Authorization: bearer x` (lowercase) or non-Bearer scheme | anonymous (and the cookie is ignored) |
| Valid credential, denied by service/privacy/role | 403 (`permission_denied`, `restricted`, ...) |
| Any credential on `/api/app/**` or the anonymous pairing routes, invalid | still served anonymously |

### Default response headers

Spring Security's header writer on every response (Live): `Cache-Control: no-cache, no-store, max-age=0, must-revalidate`,
`Pragma: no-cache`, `Expires: 0`, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `X-XSS-Protection: 0`.
Skipped (all three cache headers) when the handler already set `Cache-Control` (`/api/pair/jwks`, Live). HSTS,
`Referrer-Policy`, a second `X-Frame-Options`, `X-XSS-Protection: 1; mode=block` and `Via` come from the Caddy edge,
not from Backend.

## 4. Request headers and filters

### Headers read

| Header | Read by | Effect |
|---|---|---|
| `Authorization` | `ConnectionAuthFilter.kt:144-145`, `JwtAuthFilter.kt:115-125` | credential; presence disables the cookie |
| `Cookie: iw_client` | `ConnectionAuthFilter.kt:156` | web credential |
| `X-Web-Request` | `ConnectionAuthFilter.kt:97` | must equal `1` for cookie non-GET/HEAD |
| `X-App-Version` | `F/push/web/ClientVersionFilter.kt:45`, `F/clients/web/ClientActivityFilter.kt:53`, `F/push/web/DeviceController.kt:27`, `F/sport/web/SportAttemptController.kt:41` | `<version> (<code>); <android\|ios>; <distribution>`, regex `F/push/model/ClientVersion.kt:17-19`, max 100 chars, version max 32; invalid -> ignored |
| `X-Client` | `ClientActivityFilter.kt:40`, `DeviceController.kt:26`, `SportAttemptController.kt:36`, `F/connections/web/ConnectionsController.kt:61`, `F/users/web/UserController.kt:77` | `key=value; ...` parser `F/clients/model/ClientHeader.kt:54-74`: max 512 chars, key `[a-z]+`, value `[A-Za-z0-9._/+-]{1,64}`, first duplicate wins, needs known `kind` (`android/ios/web/agent/mcp`) and `version`; bad `channel` (`[a-z0-9-]{1,16}`) or `install` (UUID) dropped; never fails a request. Go trims ASCII whitespace only and takes only a canonical `install` ([Go differences](#go-differences)) |
| `User-Agent` | `ClientActivityFilter.kt:45` | agent fallback `^itmo-widgets-agent/([A-Za-z0-9._+-]{1,64})` (`ClientHeader.kt:76-80`) |
| `X-Real-IP` | `P/http/ClientAddress.kt:18` | see section 5 |
| `Accept-Language` | `F/connections/service/ScopeTexts.kt:25-39` | scope/grant texts; default locale `ru` (`spring.web.locale=ru`) |
| `Content-Length` | `RequestBodyLimitFilter.kt:32` | 413 over 2 MiB |
| `Content-Type` | Spring MVC | JSON body routes need `application/json` (or `+json`); Go: 415 without it for any method and body |

`X-Forwarded-For` and `X-Forwarded-*` are never used.

### Filter order (outermost first)

| # | Filter | Order / URL pattern | Behavior |
|---|---|---|---|
| 1 | `HttpCounterFilter` | `HIGHEST_PRECEDENCE`, `/api/*`, dispatch REQUEST + ASYNC (`P/metrics/HttpCounterFilterConfig.kt:18-26`) | counts every `/api/` answer incl. 413/401/403 from inner filters (section 7) |
| 2 | `RequestBodyLimitFilter` | `HIGHEST_PRECEDENCE + 1`, all paths (`@Component`, `RequestBodyLimitFilter.kt:27-29`) | 2 MiB cap, before auth |
| 3 | Spring Boot built-ins (character encoding UTF-8, form content, request context) | Boot defaults | no wire effect |
| 4 | Spring Security chain | order -100: header writer, ..., `ConnectionAuthFilter` -> `JwtAuthFilter` (`SecurityConfig.kt:42-43`), anonymous, exception translation, authorization | auth, 401/403 |
| 5 | `ClientVersionFilter`, `ClientActivityFilter`, `ActiveWeekFilter` | `LOWEST_PRECEDENCE`, `/api/*` (`F/push/service/ClientVersionFilterConfig.kt:12-17`, `F/clients/service/ClientActivityFilterConfig.kt:12-17`, `F/activity/service/ActiveWeekFilterConfig.kt:12-17`); relative order unspecified, they are independent | recording only; never fail or alter the request |
| 6 | DispatcherServlet | - | controllers, `GlobalExceptionHandler` |

- The two auth filters are `@Component`s, so Boot also registers them as plain servlet filters (lowest order); being
  `OncePerRequestFilter`s with the same name, that second pass is a no-op. Run them once in Go.
- Group 5 sees only requests the security chain let through; anonymous requests are not recorded.
- `ClientVersionFilter.kt:22-39`: bearer-authenticated only (`UsernamePasswordAuthenticationToken`, i.e. not
  connections), valid header, not `POST /api/device/register-device`; `ClientVersionService` writes at most once per
  `itmowidgets.client-version.refresh` (1h) for an unchanged build.
- `ClientActivityFilter.kt:37-58` (ADR 0034, `docs/contracts/clients.md`): connection -> `X-Client` whose `kind`
  equals the connection's client, else agent `User-Agent`; bearer -> `X-Client` with app kind (instance = `install` or
  a legacy per-user/platform instance), else legacy `X-App-Version`.
- `F/activity/web/ActiveWeekFilter.kt:23-34`: any authenticated request -> one `stats_user_active_weeks` row per
  account per Moscow week, de-duplicated in memory (`F/activity/service/ActiveWeekRecorder.kt:12-34`).

## 5. Rate limiting and client address

### `WindowLimiter` (`P/ratelimit/WindowLimiter.kt:11-32`)

- `limit` acquisitions per key per fixed window; window start = `millis - floorMod(millis, window)`, i.e. aligned to
  the Unix epoch (minute/hour boundaries in UTC), not sliding, not per first request.
- Denied attempts are not counted. In memory per instance. When more than 10 000 keys, windows older than the current
  one are dropped.

| Use | Key | Limit | Thrown/answered | Source |
|---|---|---|---|---|
| Agent/MCP routes | connection id | 60 / 1 min | filter 429 "Too many requests" | `F/connections/service/ConnectionAuthService.kt:31,66-67,75` |
| Agent long-poll `GET /api/client/events` | connection id | 120 / 1 min | same | `:30,74` |
| Web connections | - | none | - | `:65` |
| Pairing renew | connection id | 10 / 1 h | "Too many renewals, try again later" (after the 404 check) | `F/connections/service/PairingService.kt:94,140,644` |
| Pairing claim | challenge id | 1 / 1 s | "Claim at most once a second" (first statement) | `:95,330` |
| Pairing open | user id | 30 / 10 min | "Too many codes opened, try again later" (first statement, counts not-found opens) | `:96,179,645` |
| Pairing approve/decide | user id | 20 / 1 h | "Too many pairing decisions, try again later" | `:97,217,646` |
| Sheet rule analysis | viewer id | `sheet-rules.user-requests-per-hour` (5) / 1 h, only when an analysis is due | "Too many sheet analyses, try again later" | `F/sheets/service/SheetRuleService.kt:34,44` |
| Pairing create (not `WindowLimiter`) | client address | 10 unclaimed challenges / 10 min, counted in the DB | "Too many pairing codes, try again later" | `PairingService.kt:122-124,630,635` |

All 429s: `{"success":false,"data":null,"error":{"message":"<text above>","code":"rate_limited"}}`, no `Retry-After`.
Service limiters run inside `@Transactional` methods, so a slot is consumed even when the request fails afterwards.

### `ClientAddress` (`P/http/ClientAddress.kt:13-28`)

- `X-Real-IP` (trimmed) is used only when it matches `^[0-9A-Fa-f:.]{2,64}$` AND the direct peer
  (`request.remoteAddr`) matches the same regex and is loopback or Java "site-local" (`10/8`, `172.16/12`,
  `192.168/16`, IPv6 `fec0::/10`; NOT `fc00::/7`, NOT `100.64/10`; IPv4-mapped IPv6 counts as IPv4). Otherwise the peer
  address, truncated to 64 chars.
- Used by `POST /api/pair/challenges` (`PairingController.kt:27`) and `POST /api/client/pair/renew`
  (`ClientController.kt:51`); stored as the challenge's client IP. `server.forward-headers-strategy` is unset.
- Go (`httpx.ClientAddress`): the same regex checks and the same 64-character cut, but the trusted peers are the
  networks of `TRUSTED_PROXIES` (comma-separated CIDRs or addresses). Its default is exactly the set above:
  `127.0.0.0/8,::1/128,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fec0::/10`. An IPv4-mapped IPv6 peer is unwrapped
  before the check.

## 6. `OutboundHttpClient` (`P/http/OutboundHttpClient.kt`, `P/http/OutboundMessages.kt`, `P/http/HttpRedaction.kt`)

| Setting | Behavior | Source |
|---|---|---|
| Connect timeout | per client, > 0 | `OutboundHttpClient.kt:38,46,59` |
| Request timeout | per hop (each manual redirect gets its own); the JDK timeout ends when the response headers arrive. Go's hop timeout also covers reading the body | `:39,47,94` |
| Body limit | reads up to `max+1` bytes; over -> `ResponseBody.TooLarge`, nothing kept; `readBody(status)` false -> stream closed, `NotRead` | `:40,48,83-88,101-106` |
| Redirects `Never` | every 3xx returned to caller | `:17,60` |
| Redirects `Normal` | JDK follows, except https -> http; the JDK returns the 5th 3xx of a chain to the caller. Go follows up to 10 requests per chain, then `TOO_MANY_REDIRECTS`, and drops `Authorization` and `Cookie` on a redirect to another host ([Go differences](#go-differences)) | `:20,60` |
| Redirects `Manual(max)` | GET only; on 301/302/303/307/308 follow `Location` (trimmed, relative resolved against the current URI), same headers; missing/invalid `Location` -> `BAD_REDIRECT`; more than `max` hops -> `TOO_MANY_REDIRECTS`; response carries last URI | `:26-30,69-82,120-130` |
| Proxy / cookies | passed to the JDK client as given | `:42-43,61-64` |
| Failures | `IOException`/interrupt -> `OutboundHttpFailure(NETWORK)`; message `<ERROR> <METHOD> <redacted target> [<CauseSimpleName>]`, cause not attached. Go keeps the shape with its own cause names: `timeout`, `connect timeout`, `connect`, `tls`, `canceled`, `io` | `:110-117`, `OutboundMessages.kt:39-48` |
| Redaction | target `scheme://host[:port]/rawPath` + `?<redacted>` if any query; headers by name only; body as `N bytes` | `HttpRedaction.kt:13-22`, `OutboundMessages.kt:13-22` |

| Caller | Redirects | Body limit | Timeouts (connect/request) | Extra |
|---|---|---|---|---|
| Reviews sync `F/reviews/service/ReviewsApiClient.kt:73-81` | `Normal` | 5 MiB (`:173`) | 10s / 30s | ETag, asserts no open transaction (`:84`) |
| Gemini `F/reviews/service/GeminiClient.kt:61-72` | `Never` | 1 MiB (`:170`) | 10s / 90s | HTTP proxy `proxy-host:proxy-port` left unresolved (DNS per connection); key in `x-goog-api-key` header only |
| ISU `F/reviews/service/IsuClient.kt:89-97` | `Manual(10)` (`:265`) | 5 MiB (`:267`) | 10s / 30s | in-memory cookie store seeded with the identity cookie |

Other outbound I/O does not use this client: MyITMO library, Firebase, the sheet-analyzer unix socket, the sport API,
and the JWKS fetch (jwks-rsa).

## 7. Daily counters (`P/metrics/`)

- Owners declare a `DailyMetric` (name `^[a-z][a-z0-9_]{0,31}$`, `DailyMetric.kt:10-19`) once; a second declaration
  fails startup (`DailyCounters.kt:28-31`). Declared: `http`, `http_ms` (`HttpCounters.kt:8,11`), `sport_attempt`,
  `sport_attempt_priority`, `sport_attempt_report`, `sport_attempt_reported`, `friends`, `push`, `pairing`, `myitmo`.
- `increment(dim1, dim2 = "", amount = 1)` (`DailyCounters.kt:83-90`): key `(day, metric, dim1, dim2)` where `day` is
  the Europe/Moscow date of `clock.instant()` at increment time; labels `^[A-Za-z0-9._-]{0,64}$`, `dim1` non-empty,
  amount > 0, else dropped with a WARN; never throws, never touches the DB (`:44-65`).
- Inside an active transaction the increment is applied after commit and dropped on rollback (`:50-58`).
- Buffer: `ConcurrentHashMap<key, Long>` (`:25,67-69`). `drain` removes each key atomically (`:37-39`).
- Flush (`DailyCounterFlusher.kt:17-51`): dedicated daemon thread, fixed delay 60 s (first after 60 s), plus one final
  flush on shutdown after the scheduler stops (waits up to 10 s). Write = one transaction of batched upserts
  `INSERT INTO stats_daily (day, metric, dim1, dim2, value) ... ON CONFLICT (day, metric, dim1, dim2) DO UPDATE SET value = stats_daily.value + excluded.value`
  (`DailyCounterStore.kt:12-28`). A failed write restores the counts for the next flush.
- HTTP metrics (`HttpCounterFilter.kt:35-78`, `HttpCounters.kt`): for every `/api/*` answer, `http` += 1 with
  dim1 = route group, dim2 = `2xx`..`5xx` (1xx not counted); `http_ms` += 1 with dim2 = latency bucket
  `10,25,50,100,250,500,1000,2500,5000,inf` (upper bound in ms, inclusive). Route group = first literal segment
  after `/api/` of the matched route PATTERN (`/api/users/{isu}` -> `users`), `[a-z0-9-]{1,64}`, else `other`; requests
  answered by the security chain are matched as the dispatcher would (405/406 -> `other`). An exception escaping the
  chain counts as 500. Async (`GET /api/client/events` parked) counts once at the async dispatch with its status and
  is not timed.
- Reading: `DailyCounterReader.kt` sums by day/dim2 or dim1/dim2 over a `StatsPeriod`; days without rows are absent,
  callers zero-fill; `LatencyPercentiles.kt` interpolates linearly inside buckets (first starts at 0, `inf` reads as
  5000, result rounded half-up to int, null when nothing timed).

## 8. Other platform behavior

- `Clock` bean: `Clock.system(Europe/Moscow)` (`P/config/Config.kt:13-14`). All time comes from it
  (`docs/architecture.md` rules, enforced by `ArchitectureTest`). `Instant`s are zone-free; `LocalDate.now(clock)`,
  days and weeks are Moscow. `StatsPeriod` (`P/stats/StatsPeriod.kt`): Moscow days, default last 30 days, `to` in the
  future -> 400 `invalid_request_data` "to is in the future", `from` after `to` -> "from is after to", more than 1100
  days -> "The period is over 1100 days".
- DB: `spring.jpa.properties.hibernate.jdbc.time_zone=UTC`; open-in-view off; no upstream I/O inside a transaction.
- `@EnableRetry` (`Config.kt:10`) and `@EnableScheduling` (`Application.kt:20`) are used by features.
- Locale: `spring.web.locale=ru` with the Accept-Language resolver. Only `ScopeTexts` reads it: bundle
  `src/main/resources/messages/scopes_<lang>.properties`, UTF-8, keys `scope.<ConnectionScope enum name>.title|description`
  and `grant.identity.title|description`; `scopes_ru` is complete, `scopes_en` has only the two `grant.identity` keys;
  any missing language or key falls back to `ru` (`ScopeTexts.kt:18-43`). No base `scopes.properties`.
- `src/main/resources/static` and `templates` are empty (nothing is served outside `/api`; such paths are 401
  anonymously). `src/main/resources/ai/*` are prompt/schema files of the AI features.
- Logs never contain tokens, bodies, query strings or exception messages of rejected credentials (`SafeDiagnostics`,
  `JwtAuthFilter.kt:102-107`); `logging.level.org.hibernate.engine.jdbc.spi.SqlExceptionHelper=OFF`.

## Go differences

Every place where the Go runtime deliberately does not reproduce the Kotlin/JVM behavior: accidents of the JVM and
of Spring that no released client depends on ([README](README.md#rules-for-the-port), "not ported"), and what the
multi-node design adds. Everything not listed here is ported as the sections above describe. A new difference is
added here in the change that makes it.

| Area | Kotlin | Go | Who could notice |
|---|---|---|---|
| UUID in a path segment | `UUID.fromString` leniency: shorter groups (`1-2-3-4-5`) read as a UUID | canonical form only: 36 characters, 8-4-4-4-12 hex digits, any case (`httpx.PathUUID`); anything else is 400 `invalid_request` "Invalid request parameter" | a client that sends a non-canonical id; no released one does |
| `install` in `X-Client` | `UUID.fromString` leniency | the same canonical rule (`client.ParseUUID`); a non-canonical `install` is dropped like any bad one | the same |
| UUID in a JSON body | Jackson: `UUID.fromString` leniency, also 24-character base64 of the 16 bytes | canonical form only, also behind a pointer, in a list or as a map value (`jsonx`); anything else is 400 `invalid_request` "Invalid request body". Writing is unchanged (lowercase canonical) | the same |
| Null element of a list of numbers in a body (`POST /api/sport/sign/sync` `[null]`, `[1,null]`) | Jackson keeps the null in the `List<Long>`; what happens then is an accident of the query: `[null]` is a 500, `[1,null]` is 200 and books 1 | 400 `invalid_request` "Invalid request body" (`jsonx`); review `flowIds` keep Kotlin's explicit check, 400 `invalid_request_data` "Invalid flows" | nobody: the app sends lesson ids it read from My ITMO |
| `X-Client` trimming | Kotlin `trim()`: any Unicode whitespace around keys and values | ASCII whitespace only (space, tab, CR, LF, VT, FF); a value with other whitespace fails its pattern and is dropped | nobody in practice |
| Admin audit `target` (200) and `details` (1000) | cut in UTF-16 units (`take`), which can split a surrogate pair | cut in characters (Unicode code points), as PostgreSQL counts `varchar(n)` (`internal/platform/audit`) | admins reading the audit, only for text with characters outside the BMP (emoji) |
| Outbound failure text | `<KIND> <METHOD> <redacted target> [<CauseSimpleName>]` with JDK class names (`HttpTimeoutException`, `ConnectException`, ...) | the same shape with the cause names `timeout`, `connect timeout`, `connect`, `tls`, `canceled`, `io` (`outbound.Cause*`) | operators reading logs; callers branch on the kind, never on the text |
| Outbound redirects, `Normal` policy (reviews sync) | the JDK client returns the 5th 3xx of a chain to the caller | up to 10 requests per chain (`outbound.NormalRedirectLimit`), then a `TOO_MANY_REDIRECTS` failure; https -> http is still returned to the caller | operators, only if the Reviews project redirects in a loop |
| Outbound headers on a redirect, `Normal` policy | the JDK client's own rule | net/http's rule: `Authorization` and `Cookie` are dropped on a redirect to a host that is neither the original one nor its subdomain | nobody today: reviews sync sends neither |
| Outbound hop timeout | the JDK request timeout ends when the response headers arrive; reading the body is not bounded by it | the per-hop timeout also covers reading the body (up to the body limit) | operators: a body that trickles in fails as `timeout` instead of hanging |
| ITMO.ID `isu` and `auth_time` claims | java-jwt `asInt` / `asLong` | JSON integers only (no fraction, exponent or string), `isu` within 32 bits; anything else counts as no claim (no `isu`: anonymous; no `auth_time`: recent sign-in required) | nobody: ITMO.ID writes integers |
| JWKS | jwks-rsa: key values decoded with a padding-tolerant base64url decoder; its default fetch limit of 10 a minute | unpadded base64url only (RFC 7518); 10 fetches in any sliding 60 s window; a fetch times out after 10 s | nobody unless ITMO.ID changes its key encoding |
| Request bodies | a body route without a JSON media type is 415, except an empty body without `Content-Type`, which was 400 "Invalid request body" | without a JSON media type 415 "Request could not be handled" for any method and any body; with one, an empty or unreadable body is 400 "Invalid request body" (`httpx.ReadJSON`) | a client that posts no body and no `Content-Type` |
| 405 | no `Allow` header (the handler drops the exception's headers) | `Allow` lists the path's methods, as the OPTIONS answer does | HTTP tools; no client reads it |
| OPTIONS `Allow` order | the order of Spring's method set for the path | fixed: GET, HEAD (with GET), POST, PUT, PATCH, DELETE, then OPTIONS | nobody |
| Enum ordinals in request bodies | Jackson accepts a number as an ordinal, except for `SharingVisibility`, `LinkCategory`, `LinkVisibility` | refused for every enum: 400 "Invalid request body" | a client that sends numbers; none does |
| Map keys in responses | `EnumMap` and `LinkedHashMap` in declaration or insertion order | sorted by key (`jsonx`); struct fields keep declaration order | nobody: key order is not part of the contract and the fixture comparison ignores it |
| `Int` and `Long` path and query values | Spring's `NumberUtils.parseNumber`: whitespace trimmed, hex (`0x1F`, `#1F`) accepted | decimal digits with an optional sign only; anything else is 400 "Invalid request parameter" | nobody |
| Connection filter failures | only a failed token lookup is caught (500 in the envelope) | a failed lookup or a failed `decide` both answer 500 `internal_server_error` in the envelope (`auth.ConnectionAuth`) | nobody in normal operation |
| Unusual paths | Spring Security's `StrictHttpFirewall` refuses `//`, a `;` parameter, `/./`, `/../`, an encoded `/`, `;` or `%` (`%2F`, `%3B`, `%25`) with 400 before the security chain: Spring's own error JSON (`timestamp`, `status`, `error`, `path`), or Tomcat's HTML page for `%2F`, without the security headers | no firewall: the path is routed as it is, so such a path matches no route: 404 `not_found` (401 `unauthorized` anonymously, by the usual security-before-routing rule; a `%2F` inside a path parameter is 400 "Invalid request parameter") in the envelope with the security headers | HTTP tools and scanners; no client builds such paths |
| Unusual methods | the firewall refuses a method outside the standard upper-case set (`get`, `PROPFIND`) with 400 and Spring's own error JSON; `TRACE` is 405 with Spring's error JSON and `Allow` of every servlet method; no security headers | the method is routed as it is: 405 "Request could not be handled" in the envelope with `Allow` of the path's methods (401 anonymously on a protected path) | HTTP tools and scanners |
| CORS preflight | no CORS configuration on either side, so no `Access-Control-*` header ever; an OPTIONS with `Origin` and `Access-Control-Request-Method` on a permitted route (`/api/app/**`) is 200 with `Allow: GET, HEAD, POST, PUT, DELETE, OPTIONS, TRACE, PATCH` | answered as any OPTIONS: `Allow` of the path's methods | nobody: the web app is served from the API's origin, and a browser on another origin fails either way |
| Request charset | the `charset` parameter of a JSON `Content-Type` decodes the body (`ISO-8859-1` reads as Latin-1); an unknown charset is 415 | the parameter is ignored and the body is read as UTF-8 | nobody: clients send UTF-8 |
| JSON nesting depth | Jackson's `StreamReadConstraints` refuse a deeply nested body (2000 levels of arrays) with 400 "Invalid request body", also inside a key no field reads | encoding/json reads up to 10000 levels; an unread key is ignored whatever its depth | nobody |
| Dates in queries | a `LocalDate` query parameter is first read in the short style of the locale (`spring.web.locale=ru`: `?date=14.12.2026`, `14.12.26`), then as ISO | ISO only (`httpx.QueryDate`): the Russian short style is 400 "Invalid request parameter" (the three schedule routes, `/api/admin/stats/*`) | nobody: clients send ISO dates |
| Reflected file download | Spring adds `Content-Disposition: inline;filename=f.txt` to an answer whose path's last segment looks like a file name with an extension it does not know (`/api/users/320192.0`, `/api/users/3.2e5`) | no `Content-Disposition`; status and body are the same | nobody: the API answers JSON to API clients, not downloads to browsers |
| Accept without JSON | an `Accept` that excludes JSON (`application/xml`) is 406 with an empty body and an `Accept: application/json, application/*+json` header | `Accept` is not read: 200 with the JSON answer | nobody: every client accepts JSON |
| OPTIONS Accept-Patch | Spring adds an empty `Accept-Patch` header to its OPTIONS answer | no `Accept-Patch` | nobody |
| Date-time precision | a value made from the clock (`Clock.system`, nanoseconds on Linux) is written with up to 9 fraction digits until it has been stored; read back from PostgreSQL it has 6 | `clock.System` truncates to microseconds, so a value has at most 6 fraction digits before and after a round trip through PostgreSQL. The format of each field is unchanged: an `Instant` field still writes its fraction in groups of three, an `OffsetDateTime` field without trailing zeros, with the same offset as Kotlin | nobody: clients parse ISO-8601; only the precision of a value from the clock differs |
| Scheduler | one Spring scheduler thread for every job: a slow job delays all others | one goroutine per job; a firing that would overlap the job's own run (or a run of its exclusive group, J2 and J3) is skipped; missed firings are not caught up ([jobs](jobs-and-integrations.md#go-scheduler)) | operators reading job timings |
| Probes | none | `GET`/`HEAD` `/api/health` and `/api/ready`, anonymous, answered before the HTTP counter and authentication, small plain JSON instead of the envelope ([multi-node](multi-node.md#health-and-readiness)) | Caddy, deploys, clients probing the slots |
| HTTP counters of requests that differ by decision | `stats_daily` `http` / `http_ms` count a request by its route group and the status class of its answer: `/api/users/me/data;x=1` `users` 4xx (Spring strips `;x=1` before matching, then the firewall answers 400); `/api/users/me%2Fdata`, a header, URL or bearer over 8 KiB and `TRACE` not counted (Tomcat answers before the filters); `Accept: application/xml` or `text/html` `users` 4xx (406); `/api/health` and `/api/ready` `other` 4xx (401) | the same counting over Go's answers: `;x=1` `other` 4xx (no route, 404); `%2F` `users` 4xx (401 or 400); a header or URL of 8-64 KiB counted by its answer (`app` 2xx, a bearer `users` 4xx), over 64 KiB not counted (the server's 431); `TRACE` `other` 4xx (405); `Accept: application/xml` `users` 2xx; the probes not counted (they run before the counter). Every other row above that changes a status class (an unknown charset, deep nesting, an unusual method, a Russian date, a null element of a number list, a path ISU with spaces) moves its request between classes the same way. Both count a CORS preflight in the group of the route it asks for and a plain OPTIONS in `other` | admins reading the traffic statistics: a few requests of scanners and probes land in another group or class |
| Node header | none | `X-Node: <NODE_NAME>` on every response, the security chain's 401 and 404 included | clients, operators |
| Startup log | Spring's own beans log | one INFO line per module: `module on`, or `module off` with the switch and the reason (`FEATURE_LINKS_ENABLED=false`, `AI_SUMMARY_ENABLED=false`, a missing key), own-switch modules included | operators |
| Probe command | none | `backend healthcheck` asks `/api/ready` on `127.0.0.1:${SERVER_PORT}` (`-health`: `/api/health`) and exits 0 on 200, so an image needs no shell | operators |
| Lease release on shutdown | none (one process) | logged at INFO "leader lease released", not as a lost lease | operators reading the logs |
| Flyway history row `<< Flyway Schema Creation >>` | Flyway writes it when it creates the schema itself | refused like any row type it does not write; it appears only when Flyway created the schema, never on the production database | nobody outside test schemas |
| Connection limits | Tomcat defaults (`server.*` unset): a request line or headers over 8 KiB are 400 with Tomcat's HTML error page, no security headers | request line and headers within 10 s, a request body within 60 s (the deadline is lifted once the body is read, so long answers such as the long-poll are not limited), idle keep-alive connections closed after 2 min, request line and headers up to 64 KiB (net/http allows 4 KiB more), above that 431 with net/http's plain-text answer | a very slow client; a request with 8-64 KiB of headers or URL, which Tomcat refused |
| Logs | Logback text lines | `log/slog` JSON lines on stdout | operators and anything that parses the logs |
| Database pool | HikariCP default of 10 connections | `DB_MAX_CONNS`, default 20 (nested `InNewTx` transactions need spare connections) | the database: up to 20 connections per instance |
| Migrations | Flyway at every start of every process | only the active instance migrates, on taking the lease; a schema older than V44 is bootstrapped first ([multi-node](multi-node.md#migrations)) | operators; the database sees the same history rows and checksums |
| Requests before the schema is ready | the process does not listen until Flyway has finished | listens from the start; until its first lease step succeeds (the `job_leader` table exists, so the schema is V44 or later, or the database is a replica) every request but `/api/health` and `/api/ready` answers 503 `internal_server_error` "The service is starting, try again shortly" in the envelope with `Retry-After: 5` and the security headers, counted nowhere. On a schema older than V44 (an empty database, the cut-over from Kotlin's V43) that is while the bootstrap migration runs; once open it never closes (`internal/app`, package doc) | deploy smoke checks and clients during the first start of a Go image; they wait for a 200 instead of getting a 500 |
| Feature switches | `AI_SUMMARY_ENABLED`, `REVIEWS_SYNC_ENABLED`, `SHEET_RULES_ENABLED` and the connection switches only | plus `FEATURE_<NAME>_ENABLED` for every module ([README](README.md#modules)); a name that matches no module is a startup warning | operators |

### Feature differences

What the feature modules of wave 1 deliberately do differently. The same rule applies: accidents of the JVM, of
Spring or of the single process are dropped, behavior a client or the database relies on is kept.

| Area | Kotlin | Go | Who could notice |
|---|---|---|---|
| Firebase key (push) | a configured key path that is missing or unreadable fails the start | a warning at start; devices still register, pushes are only logged, as with no key at all | operators |
| Push transport | a `NetHttpTransport` and gzip workaround around the Firebase SDK | the Go Admin SDK as it is; the workaround and its test are not ported | nobody |
| Device of an install at registration | an arbitrary row of the install | the row with the latest `last_login` | nobody: an install has one row in practice |
| `created_at` of a new device or user, `enrolled_at` | the column default `now()` (database clock) | the injected clock | nobody outside tests |
| `appVersion` length (32) | UTF-16 units | characters, as `varchar(32)` counts | nobody |
| My ITMO responses | every field of the library model is decoded; a malformed unused field fails the call | only the fields the backend uses are decoded; a body over 16 MiB is a malformed body | nobody unless My ITMO breaks an unused field |
| My ITMO call deadline | OkHttp has no call deadline | 60 s per hop; a caller that went away gets an error that is not counted as a My ITMO failure | operators reading the `myitmo` counter |
| My ITMO refresh token seed | at startup | before the first token read | nobody |
| Credential rotation (My ITMO refresh, ISU login) | no guard across processes | a session advisory lock per credential around the upstream call, then a compare-and-set of the stored value ([multi-node](multi-node.md#leader-lease)) | nobody on one host |
| Overlapping route patterns | Spring routes by specificity | the router does the same on top of `ServeMux`: fewer `{name}` segments first, then the longer pattern | nobody |
| Stuck runs of reviews sync, AI summaries, sheet rules | cleared at every start | a work lease with a holder and an expiry (10 min, 10 min, 30 min); a claim Kotlin left without a holder is honored for as long as Kotlin's own stale rule | operators: a run lost mid-way is taken over after the expiry, not after a restart |
| Sheet rule row of a stopped run | stays `RUNNING` until the next start | goes back to `PENDING` without spending an attempt; the tick also fires when only `RUNNING` rows exist | users waiting for a rule |
| Sheet rule number literals | re-written through Jackson before storing, and again when a stored rule is read (a stored `2.50` is answered as `2.5`) | stored as the analyzer sent them (`1.0` stays `1.0` until jsonb normalizes it) and answered as jsonb holds them (`2.50`); the numbers are equal | nobody |
| AI summaries or sheet rules switched on with an invalid config | the process does not start | a warning; the module behaves as switched off | operators |
| Gemini key seed | at startup | at the first run, when the configured key is not empty | nobody |
| ISU verification kick at startup | one run right after the start | not reproduced; the schedule and the kicks after a save cover it | users verified a few minutes later after a restart |
| Sport alternation (auto or free queue) | a flag in memory, flipped after a successful pass | decided by the tick time: odd Moscow minute auto, even free | users: after a failed pass the other queue still gets its turn |
| Sport runs at startup | J1 and J2 once per process start | job `sport.startup`: J1 then J2 once per term of the leader lease | nobody |
| J1 dictionary writes | select then save, safe under the single scheduler thread | single-statement upserts | nobody |
| Update log of a cancelled J2 | a `FAILED` row | no row when the job was cancelled or lost the lease | operators |
| Current auto and free queues | `GROUP BY` without an order | the same rows with an `ORDER BY` | nobody: the order was arbitrary |
| Lists in a query (`?ids=1,,2`, `?isu=1,,2`) | a null element: skipped by luck in sport, a 500 in reviews | sport skips the empty part; reviews answers 400 `invalid_request` | a client that sends an empty part; none does |
| Pairing code normalization | Java upper-casing turns the German sharp s into `SS` | no such expansion | nobody: codes are ASCII |
| Client registry URLs | Java `URI` host parsing with its edge cases | `https` with a non-empty host | operators entering a registry URL |
| Connection updates | dirty fields only | the row is locked and saved whole | nobody |
| Parked long-poll of client events | woken only by the in-memory signal of the same process | also rechecks `last_event_seq` every 5 s, so an event appended by another instance arrives | agents: at most 5 s later across instances |
| ID token for `/api/users/me` | Jackson coercions: `isu` as a string is accepted | `isu` must be a JSON integer and the groups claim is parsed strictly; a string `isu` is 409 "Not found isu in idToken" | nobody: ITMO.ID sends an integer |
| User without a settings row | 500 | the SQL defaults (FRIENDS, FRIENDS, ALL) | nobody: every user has the row |
| Groups of one course in a profile | sorted by name in UTF-16 order | sorted in byte order | nobody for real group names |
| Friendship push | handed to an in-memory executor queue of 256 with an abort policy; a full queue drops the push | sent after the commit on a goroutine of its own, bounded by 10 s; no queue and no cap, the answer does not wait for FCM | nobody: at most once and lost with the process, as before |
| Moderation lists (cases by status, active restrictions, active reports) | no tie-breaker | `id` as the last sort key | moderators: a stable order |
| Moderation settings audit and upserts | the key order of the request's JSON map | the order of the enum types and keys | admins reading the audit |
| Moderation policy cache (30 s) | also used inside read-only transactions | used only outside a transaction | nobody |
| `GET /api/moderation/restrictions?isu=` (empty) | Spring's own binding error | 400 "Request could not be handled" | nobody |
| Teacher names without My ITMO bound | `IllegalStateException` | treated as a temporary outage; names stay null | nobody in a complete process |
| Two feature-use rows naming one feature | the application context fails to start | the start panics in the admin wiring and the route checks again (500) | nobody: a programming error either way |
| Sport catalog without a My ITMO credential | J1, J2 and J3 fail with AUTH and log an error on every run | the jobs idle, logging once at INFO that the catalog is off and once that it resumes when a credential is stored; no `FAILED` update log rows. A failure is logged by its message, not by the exception type | operators |
| Booking ids of one sync | `POST /api/sport/sign/sync` books with `INSERT ... SELECT FROM sport_lessons WHERE id IN (...)`, no ORDER BY: the new `sport_bookings` ids follow the physical order of the catalog rows, which the places-limit pass rewrites one row at a time in the order of My ITMO's answer. The friends feed (`GET /api/sport/friends/sport-bookings`) reads bookings without an ORDER BY | the same INSERT; the places-limit pass updates the changed rows in one statement, so the physical order, and with it the order of the ids of one sync, may differ. The friends feed orders by booking id | nobody: the ids are on no answer; the feed order of two bookings of one friend made by one sync is unspecified on Kotlin (heap order) and by id on Go |
| Account deletion, open moderation cases | one `UPDATE moderation_cases` per target type over the account's targets | withdrawn per target through the moderation port, in the same transaction and order | nobody: the same rows |
| Admin audit page | loads the actors' groups with their summaries | reads the summaries without groups, and skips the user and teacher lookups when the page names none | nobody: the same response with fewer queries |

Kotlin behavior that looks wrong and is ported as it is (each is a candidate for its own issue after the cut-over):
a push that is only logged is still counted `SENT`; `DeviceService` logs the ISU for a known device and the user id
for a new one; `findOldestActiveEntry` has no tie-breaker; a race at a section's cap can admit one extra subscriber;
the free pass spends a lesson's turn even when sending fails; friends' bookings show cancelled queue entries while
own bookings do not; an event's dedup key is checked in full but stored cut to 100 characters; an ID token that
fails verification answers 500; `POST /api/friends/add` and `GET /api/friends/get` answer 405; the ISU check is
queued after every save of a review, changed or not; a restored sheet verdict keeps its old `checked_at`; a stored
moderation policy that is invalid gives the reader 400.

## Go porting notes

### Recommendations

- Envelope (never `omitempty` here; `Unit` -> `Data: struct{}{}`, which encodes `{}`):

  ```go
  type apiResponse struct {
      Success bool          `json:"success"`
      Data    any           `json:"data"`
      Error   *errorDetails `json:"error"`
  }
  type errorDetails struct {
      Message string `json:"message"`
      Code    string `json:"code"`
  }
  ```

  Two writers: `writeJSON` (`Content-Type: application/json`) for handlers and `writeFilterError`
  (`application/json;charset=UTF-8`) for auth/limit middleware and the 401 entry point.
- Encoding: `enc := json.NewEncoder(&buf); enc.SetEscapeHTML(false)`, then strip the trailing `\n` before writing.
  Initialize every slice (`[]T{}`) so it never encodes as `null`. Use pointers for nullable fields; no `omitempty` on
  response structs except `PairingPreview.protocol/app/grants` and the FCM/event payloads (encode those with a
  null-dropping step, mirroring `NON_NULL` content inclusion).
- Field order: declare struct fields in Kotlin constructor order (not required by clients, but keeps diffs with the
  fixtures trivial).
- Times: custom types. `Instant` -> UTC, `2006-01-02T15:04:05` + fraction padded to 3/6/9 digits only when non-zero +
  `Z`. `OffsetDateTime` -> keep the value's offset, `Z` for zero, fraction with trailing zeros stripped (Go
  `time.RFC3339Nano` matches this one). `LocalTime` -> `15:04:05[.fff...]`, parse `15:04` too. Decoding
  `OffsetDateTime`: accept `2006-01-02T15:04Z07:00` (no seconds) as well as RFC 3339, then `.UTC()`.
  Normalize DB-read `timestamptz` values to UTC before encoding (pgx returns `time.Local`-based values).
- Decoding: pre-fill the struct with the Kotlin defaults, decode with `json.NewDecoder(r.Body).Decode(&v)` once (ignores
  trailing content like Jackson here), no `DisallowUnknownFields`. Then check required non-null fields yourself
  (track presence with `json.RawMessage`/pointers) and answer 400 `invalid_request` "Invalid request body". `null` into
  an `int`/`bool` leaves zero (matches); `null` into a required string must be rejected explicitly. Reject a
  missing/non-JSON `Content-Type` on body routes with 415.
- Enums: string types with an explicit allowed set (`jsonx.Enum`); unknown -> 400 `invalid_request`. Ordinals are
  refused for every enum, not only the three privacy/link enums (released clients send names).
- Error mapping: Go error types mirroring each `ServiceException` (status, code, message); a router `NotFound`/`MethodNotAllowed`
  that answers "Request could not be handled" with `not_found` / `invalid_request` (405 with an `Allow` header);
  path/query parse failures -> 400 "Invalid request parameter"; panics/unknown -> 500 with the fixed text, details
  only in logs.
- Middleware order: (Go only: body read deadline -> node header and probes, see [Go differences](#go-differences)) ->
  counter -> 2 MiB body limit (413 on declared length, `http.MaxBytesReader` for chunked -> 400) ->
  security headers -> connection auth -> JWT auth -> authorization (route table of `SecurityConfig`, then 401 entry
  point) -> recording middlewares (version, client activity, active week) -> router. Authorization must run before
  routing to keep "anonymous unknown route = 401".
- JWT: `github.com/golang-jwt/jwt/v5` with a JWKS cache (e.g. `github.com/MicahParks/keyfunc/v3`, refresh on unknown
  `kid`, rate-limited). Parser options: `jwt.WithValidMethods([]string{"RS256"})`, `jwt.WithIssuer(issuer)`,
  `jwt.WithLeeway(60*time.Second)`, `jwt.WithIssuedAt()`. The original checks `exp`/`nbf`/`iat` only when present
  (java-jwt behavior, unpinned; ITMO.ID always sends `exp`), so `jwt.WithExpirationRequired()` would be a tightening.
  Then: `strings.EqualFold(claims["typ"], "Bearer")`,
  `azp` in the allowlist (enforce), `isu` must be a JSON integer within 32 bits (else anonymous). Any failure ->
  anonymous, never 401 directly.
- Rate limiter: `map[key]struct{start int64; count int}` under a mutex, `start = nowMs - nowMs % windowMs` (epoch-aligned),
  prune when > 10 000 keys. Keep the call position inside each service identical (before or after the 404 checks).
- Clock: inject a clock; load `Europe/Moscow` with `time/tzdata` embedded (distroless images lack zoneinfo).
- Daily counters: mutex map + goroutine ticker 60 s; final flush after `http.Server.Shutdown`; increments inside a DB
  transaction must be applied only after commit (collect on the tx object, apply in the commit hook).
- Security headers middleware: set `Cache-Control`, `Pragma`, `Expires` only if the handler did not set
  `Cache-Control`; always `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `X-XSS-Protection: 0`.
- Route matching: Go 1.22 `ServeMux` patterns match exact paths and route `GET` patterns for `HEAD` too (matches Spring).
  Do not add trailing-slash redirects: Spring 6+ treats `/x/` as a different (unknown) route. Evaluate
  `ConnectionRoutePolicy` regexes on `r.URL.EscapedPath()` (Spring uses the raw `requestURI`).

### Traps

1. Security before routing: an anonymous unknown route is 401, not 404 (except `/api/app/**`); an agent/MCP token on
   an unknown route is 403 `access_denied`; a not-enrolled bearer gets 403 `not_enrolled` on every path except
   `/api/app/` and the two enrollment routes, including the anonymous `/api/pair/**` routes.
2. Filter-written errors carry `application/json;charset=UTF-8`; handler responses `application/json`. Go's
   `json.Encoder` appends `\n` and HTML-escapes `<`, `>`, `&`; Jackson does neither.
3. Nulls are always written, empty lists are `[]`, `Unit` is `{}`; only `PairingPreview`'s three fields and FCM/event
   payloads drop nulls.
4. `Instant` fractions come in 3-digit groups (`.120Z`), `OffsetDateTime` fractions are trimmed (`.12Z`); each field's
   offset depends on its source (`Z` vs `+03:00`). Request bodies carry `...T07:00Z` without seconds and `LocalTime`
   `08:20`; Go's `time.RFC3339` rejects the former.
5. `encoding/json` matches keys case-insensitively and silently accepts `null` for strings; Jackson is case-sensitive
   and rejects null for non-null references, but turns `null` into `0`/`false` for primitives and ignores unknown keys
   and trailing content.
6. Auth header parsing is exact: `Bearer ` case-sensitive; the cookie is read only when there is NO `Authorization`
   header; `iwc_` bearers never reach JWT verification; the connection-token hash covers the `iwc_` prefix.
7. Connection checks run in a fixed order: reauth (cookie, admin/moderation prefixes) -> CSRF (cookie) -> DISABLED
   (403 `permission_denied`, before the route check, except `DELETE /api/client/self`) -> DENIED -> rate limit (agents
   and MCP only).
8. Resolving a connection token writes to the DB (touch every 5 min, revoke an idle web connection) and enrollment
   routes create the user inside the auth filter; both must stay in the auth path, not in handlers.
9. Rate-limit windows are epoch-aligned fixed windows, in memory per instance; some limiters run before validation
   (open, claim) and so count failed calls; pairing creation is a DB count per client address instead.
10. `ClientAddress` uses Java's `isSiteLocalAddress`: `net.IP.IsPrivate` differs (includes `fc00::/7`), so Go does
    not use it; the trusted networks are `TRUSTED_PROXIES`, whose default lists Java's site-local set explicitly.
    IPv4-mapped IPv6 peers are unwrapped. `X-Forwarded-For` is never trusted.
11. Framework 4xx keep their status with code `invalid_request` (or `not_found` for 404) and the single message
    "Request could not be handled" (Go's 405 adds an `Allow` header, Spring's had none); the long-poll backstop
    timeout becomes 500.
12. `RestrictedException` carries capability and expiry but the body has only `message` and `code`.
13. `ApiResponse<String>` routes return English sentences as `data`; they are part of the wire for released apps that
    show them. Copy them verbatim per module.
14. Bodies over 2 MiB: declared length -> 413 before auth (also counted by the HTTP counter); chunked -> 400 once the
    reader passes the cap.
15. Moscow is the zone of the `Clock`, counter days, stats periods and the hourly `azp` log; Instants on the wire are
    always UTC.
