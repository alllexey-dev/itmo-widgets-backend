# Wire compatibility

Every contract in this folder is read by clients that are already installed and
cannot be updated by a Backend release: Android 2.1 and 2.2 decode responses
with released Core, Web `/app` with its own TypeScript client. This file is the
rule every wire change follows; each contract file points here.

## Backend first, clients follow

A wire change lands in Backend first, with its tests, and reaches `dev`; Core,
Android, iOS and Web consume it afterwards. A client never ships a call or a
field that the deployed Backend does not serve yet, and a Backend change is safe
for every client in the field the day it lands: it never relies on a client
update.

## Generated OpenAPI document

[`docs/openapi.json`](../openapi.json) describes every route and its
`ApiResponse` payload, tagged by feature. It is generated from the frozen
Kotlin reference (`src/main/kotlin`): springdoc, on the test classpath only,
reads the Kotlin controllers in `OpenApiSnapshotTest`, which still runs in CI on
pull requests and fails when the file differs from that code. The Go route-set
test (`TestRouteSet`, `internal/app/routes_test.go`) fails when a route the Go
modules register is not an operation of the file, or an operation is not
registered. Regenerate it with
`./gradlew test --rerun --tests '*OpenApiSnapshotTest' -Popenapi.record=true` after a route or wire-type change and after every
rebase; never edit or merge it by hand. A changed file is a contract change:
the pull request says `Contract change: openapi`, and the change follows the
rules below.

The document describes the wire, not only the Kotlin types:

- The sealed types are `oneOf` with a discriminator and its mapping:
  `SportQueueEntry` and `SportQueue` on `type` (`free`, `auto`),
  `ModerationCaseTarget` on `targetType` (`SUBJECT_RESOURCE`, `TEACHER_REVIEW`).
  Each subtype lists every property itself, the discriminator included. Main
  code of the Kotlin reference carries only `@Schema` annotations for this, compiled against
  `swagger-annotations-jakarta` and absent at runtime; the sport types keep
  `type` as a plain property, without `@JsonTypeInfo`.
- A schema reached from a response lists every property in `required`:
  Backend writes nulls, so a nullable property is `required` with `null` among
  its types. A schema only sent also requires every constructor parameter
  without a default. `ModerationDecision.restriction` is `DecisionRestriction`,
  the response twin of the request's `RestrictionRequest` (same JSON, `days`
  always written).
- `ErrorDetails.code` lists the [error codes](#error-codes).

## Supported clients

`app.minimum` (`minVersion` of `GET /api/app/version-info`, see
[app version](app-version.md)) is the oldest Android version Backend must keep
working. The rules below hold while it is at most `2.2`; raising it above
`2.2` means revisiting this table first.

| Client | Decoder | Error mapping | What limits Backend |
|---|---|---|---|
| Android 2.0.x (code 3) | Core 1.1.6 | n/a | Told to update (`minVersion` 2.1). Its only live call is `GET /api/app/version`, read with `data!!`. FCM: an unknown `type` is only logged; a `notification` block is shown as is |
| Android 2.1, 2.1.1 (codes 4, 5) | Core 1.2.0 | 401 → unauthorized, 403 → forbidden | Unknown fields are skipped. Throwing enums: `RelationshipState`, `FriendshipEvent`, `SharingVisibility`; the sport `type` discriminator is closed. `AppVersionInfo` requires the strings `minVersion`, `latestVersion` and `note` |
| Android 2.2 (code 6) | Core 1.7.0 | same, plus 403 `restricted` → restricted | 22 of 23 enums are strict; an unknown `RestrictionCapability` becomes `ALL`, an unknown `QueueEntryStatus` becomes `null` in a non-null field (a later crash). Required fields and duplicate keys are enforced, unknown keys skipped |
| Web `/app` | hand-written TypeScript | session lost on 401 anywhere | Deployed separately from Backend |

## Allowed

- New routes.
- New optional response fields.
- New FCM `type`s in the `data` envelope (old clients log and drop them).
- New top-level FCM data keys next to `recipient_isu`, outside the `data`
  envelope (`attempt` on sport queue pushes): Android 2.1 and 2.2 read only
  `data` and `recipient_isu` from the message's data map, and iOS reads its
  custom keys by name.
- New optional request fields with a default that keeps the old behaviour, and
  new request-only enums.

## Forbidden

- A new value in an existing response enum. Moderation-only enums reach only
  Web and curl; check the client list above before treating one as safe.
- Removing or renaming a field or a route.
- Making a field nullable, or `note: null` in `version-info` (`note` stays a
  string, empty when there is nothing to say).
- A new response field the client must send back.
- A `notification` block on Android pushes: Android messages stay data-only.

The one deliberate exception: the alpha web login, agents and pairing were
removed without compatibility when [connected clients](connections.md)
replaced them (Backend `Unreleased`). Core 1.7.0 still declares
`webLoginPreview` and `approveWebLogin` (`/api/users/me/web-login/**`); an
installed 2.2 app gets 404 there and shows its error. The decode suites list
them as retired.

## Kept wire details

- The envelope `ApiResponse{success, data, error{message, code}}` and its `code`
  strings.
- The sport queue `type` property (`free`, `auto`) as a plain field, the
  `QueueEntryStatus` constant names (also database values), and the `entries`
  default of `UserSportBookingsResponse`.
- The request field `fcmToken`; the FCM keys `data` (`{type, payload}`, nulls
  omitted), `recipient_isu` and, on sport queue pushes, `attempt`
  ([notifications](notifications.md)).
- Legacy routes: `GET /api/app/version`, `POST /api/device/register-device`,
  `DELETE /api/device/current` with a body,
  `POST /api/sport/auto-sign/queue/current` (a read), and mark-satisfied by
  entry ID ([sport automation](sport-automation.md#routes)).
- `/api/app/**` stays anonymous; the deploy health check calls the
  parameterless `GET /api/app/version-info`
  ([deployment](../ops/deployment.md#delivery-pipeline)).

## Error codes

`error.code` is one of the strings below (`ErrorCode` in `platform/error`).
They never change; a new one is a contract change, and released Android tells
errors apart only by the HTTP status and `restricted`.

| Code | Status | When |
|---|---|---|
| `invalid_request` | 400 | Unreadable body, malformed path or query parameter, unknown enum name; another framework 4xx keeps its own status; 413 for a declared body over 2 MiB, before authentication (a chunked body is cut at 2 MiB and is unreadable, 400) |
| `invalid_request_data` | 400 | A readable value breaks a documented rule |
| `validation_error` | 400 | Validation rejected a request field; no route answers it today |
| `unauthorized` | 401 | Missing or invalid credentials (see [status codes](#status-codes)) |
| `reauth_required` | 401 | A web connection approved too long ago for `/api/admin/**` and `/api/moderation/**` ([connections](connections.md#fresh-approval-for-admin-routes)) |
| `invalid_client` | 401 | A confidential client app's assertion is missing or does not hold ([connections](connections.md#confidential-clients)) |
| `permission_denied` | 403 | Privacy, ownership or role denies the caller |
| `access_denied` | 403 | The security chain denied the call |
| `restricted` | 403 | A moderation restriction blocks the action |
| `csrf` | 403 | A cookie request other than `GET`/`HEAD` without `X-Web-Request: 1` ([connections](connections.md#connection-tokens)) |
| `client_session` | 403 | An ITMO.ID token of a connected client's own session ([connections](connections.md#the-client_session-rule)) |
| `not_enrolled` | 403 | An ITMO.ID token of a user who has not turned the services on ([connections](connections.md#enrollment)) |
| `recent_sign_in_required` | 403 | `DELETE /api/users/me` without a sign-in within `ACCOUNT_RECENT_AUTH` ([privacy](privacy.md#account-deletion)) |
| `not_found` | 404 | Missing resource or route |
| `business_rule_violation` | 409 | The request conflicts with a business rule |
| `conflict` | 409 | The resource already exists |
| `update_required` | 409 | A pairing needs an app that knows its protocol ([connections](connections.md#protocol-2)) |
| `identity_unavailable` | 409 | A pairing asks for `identity` while Backend has no signing key ([connections](connections.md#identity)) |
| `rate_limited` | 429 | Too many requests |
| `internal_server_error` | 500 | Anything else; details stay in the server log |

## Status codes

- 403 stays the answer when a privacy audience, a role, `permission_denied`,
  `access_denied`, `restricted` or `csrf` denies the request.
- 401 (`unauthorized`) is reserved for missing or invalid credentials and is
  never used for any of the denials above. The only other 401s are
  `reauth_required` (golden fixture `errors/reauth_required.json`): a valid web
  connection that admin and moderation routes no longer accept, and
  `invalid_client`: a confidential client app that did not prove itself on an
  anonymous pairing route.
- A request to a protected route without valid credentials (no bearer, an
  invalid or expired bearer, no or a revoked connection token) is anonymous and gets
  401 `unauthorized` with `WWW-Authenticate: Bearer` from the security filter
  chain, before any handler runs (golden fixture `errors/unauthorized.json`).
  Released Android maps 401 to its "unauthorized" error and has no automatic
  action on it (no sign-out, no retry change); Web treats it as a lost session.
- Before Backend 1.8.0 the same request got 403 with an empty body.
- `client_session` and `not_enrolled` (fixtures `errors/client_session.json`,
  `errors/not_enrolled.json`) are 403 to a valid ITMO.ID token. Released apps
  never meet `client_session`; an app installed before enrollment meets
  `not_enrolled` only until its next device registration, which enrolls.
- A verified token whose caller cannot be resolved (a database failure) is 500
  `internal_server_error`, never 401.
