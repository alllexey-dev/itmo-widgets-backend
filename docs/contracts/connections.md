# Connected clients

Wire changes follow the [compatibility rule](compatibility.md).

A user connects other clients to their account from the phone: a self-hosted
agent (`agent`, the reference one is `itmo-widgets-agent`), an MCP server
(`mcp`, `itmo-mcp`), the web version (`web`) or another client app the owner
registered (`app`). Each one is a **connection**: the client's
[registry entry](#registry), its Widgets scopes, its own connection token and,
for a client with [ITMO grants](#grants), its own ITMO.ID session that the
phone signed in for it. The design is ITMO.Widgets ADR 0040 (client platform,
[decision 0040](../decisions/0040-client-platform.md) here); this page is
Backend's side of it.

Backend never sees an ITMO token, a cookie, a pairing key, a client's private
key or a pairing secret: it relays the client's ciphertext once and stores the
`sid` of the client's ITMO.ID session and its end, so the phone can end that
session and match it on `id.itmo.ru/activity`. Every route but the bare JWKS
(`GET /api/pair/jwks`) answers the `ApiResponse<T>` envelope. Times are
ISO-8601 instants.

## Enrollment

`users.enrolled_at` and `users.consent_version` say that the user turned the
services on in the app. Every user from before V25 is enrolled.

| Route | Auth | Body | Data |
|---|---|---|---|
| `PUT /api/users/me/consent` | app bearer | `ConsentRequest {version: int}` (at least 1) | `{}` |

- An ITMO.ID bearer of a user who has not enrolled gets 403 `not_enrolled` on
  every route except `PUT /api/users/me/consent` and
  `POST /api/device/register-device`, which enroll (the registration keeps the
  stored consent version); `/api/app/**` stays reachable anonymously. The first
  bearer request no longer creates a user: only those two routes do.
- Pairing needs an enrolled user (the phone's bearer), so every connection
  starts in the app.

## Clients

A client's **kind** (`client` on the wire) decides the switches and the
client routes; its [registry entry](#registry) (`clientId`) decides what it may
request.

| `client` | Registry entry | Scopes by default | Scopes allowed | ITMO grants | Live |
|---|---|---|---|---|---|
| `agent` | `itmo-widgets-agent` | `sport` | `sport`, `friends:read`, `schedule:write` | refresh (required) | while it long-polls events |
| `mcp` | `itmo-mcp` | `reviews:read`, `links:read` | those and `sport:queue` | refresh, `itmo:sso` | never |
| `web` | `web` | `user` | `user` (fixed) | none | never |
| `app` | any later entry | its entry's | its entry's | its entry's | never |

- `agent` needs only the switch `AGENT_ENABLED`, `mcp`
  only `MCP_ENABLED`; both are on for every enrolled
  user. The web and `app` are always on; a suspended entry pairs nowhere.
- Agents were a closed beta with a per-user admin grant until Backend
  1.21.0. The grant is still stored and its deprecated admin route and
  field work ([admin](admin.md#users)), but no access check reads it. A
  later release removes the route, the field and the stored column; the audit
  actions stay for the rows already written.
- At most 5 live connections per user and registry entry
  (`maxPerUser` of the entry, else the fixed `Connections.MaxPerClient` of `internal/platform/config`).
- With its kind off, a connection's every request except `DELETE
  /api/client/self` is 403 `permission_denied`; it works again when the kind is
  back. Nothing is revoked.
- `client` gained `app` with the registry: a client shows an unknown kind as a
  generic device. No released app meets it until the owner registers such an
  entry.

### Registry

The client apps that may pair, kept by the owner alone in `connection_clients`,
`connection_client_grants` (V39) and `connection_client_keys` (V40) and edited
through the
[admin routes](admin.md#connected-client-apps). Backend caches the registry in
memory, reloads it after every write commits and every minute (another instance
sees a change within a minute). V39 seeds the three released types:

| `id` | `kind` | `name` | `deployment` | Grants (required / by default; purpose) |
|---|---|---|---|---|
| `itmo-widgets-agent` | `agent` | ITMO.Widgets agent | `self_hosted` | `widgets:sport` (no / yes), `widgets:friends:read` (no / no), `widgets:schedule:write` (no / no), `itmo:refresh:student-personal-cabinet` (yes / yes; «чтобы записывать вас на физкультуру») |
| `itmo-mcp` | `mcp` | ITMO MCP | `self_hosted` | `widgets:reviews:read` (no / yes), `widgets:links:read` (no / yes), `widgets:sport:queue` (no / no), `itmo:refresh:student-personal-cabinet` (no / yes; «чтобы ИИ-ассистент видел ваше расписание, зачётку и заявки»), `itmo:sso` (no / no; «чтобы ИИ-ассистент видел баллы БАРС и входил в другие сервисы ИТМО») |
| `web` | `web` | ITMO.Widgets в браузере | `hosted` | `widgets:user` (yes / yes) |

An entry: `id` (a slug, `[a-z0-9][a-z0-9-]{0,63}`), `kind`, `name` (1-60
characters, shown on the phone), `homepage` and `iconUrl` (https, at most 200
characters, or null), `deployment` (`self_hosted`: on the user's own machine for
that user alone; `hosted`: a service holding many users' data), `auth`
(`public`: cannot prove who it is, a CLI, an MCP server, a desktop app;
`confidential`: proves itself with a [client assertion](#confidential-clients)),
`status` (`active`, `suspended`), `maxPerUser` (1-100 or null), `returnUrl`
(https, at most 200 characters, or null: where the phone sends the user after
approving a pairing the client opened on the same phone), `keys` (a
confidential entry's Ed25519 public keys, several at once for rotation, each
`{kid, publicKey}`: `kid` 1-64 characters of `[A-Za-z0-9._-]`, `publicKey`
base64url without padding of the raw 32-byte key) and its grants in order, each
with `required`, `requestedByDefault` and `purpose` (the owner's Russian text of
why this client needs it, 1-200 characters, or null; the app shows it after
«Зачем: », so it starts in lower case and does not repeat the grant's own
description).

Every write and every pairing checks the policy: `itmo:sso` only for a
`self_hosted` entry, and a `web` entry has no `itmo:*` grant. A write also needs
known grant ids, each at most once, at least one `widgets:*` grant or
`identity`, no keys on a `public` entry and distinct, well-formed keys; the
kind of an existing entry never changes. A `confidential` entry without keys
is stored but cannot pair (every create is 401 `invalid_client`). Suspending an entry revokes every live
connection of it and ends its pending challenges in the same transaction; the
phones then end their ITMO sessions as after any revocation.

### Grants

A grant is one thing the phone can hand a client. Ids are exact strings:

| Grant | Made by | What the client gets |
|---|---|---|
| `widgets:<scope>` | Backend | the connection token works on that [scope](#scopes): `widgets:sport`, `widgets:friends:read`, `widgets:schedule:write`, `widgets:reviews:read`, `widgets:links:read`, `widgets:sport:queue`, `widgets:user` and the optional [watch grants](#watch-grants) |
| `identity` | Backend | a JWT Backend signs with the user's ISU and name, once at the claim ([identity](#identity)); any kind of client |
| `itmo:refresh:<oidcClient>` | phone | the refresh token of the client's own ITMO.ID session for that ITMO OIDC client, `<oidcClient>` 1-64 characters of `[a-z0-9-]`: `student-personal-cabinet` (MyITMO), `student-personal-cabinet-dev` (the test My ITMO), ... |
| `itmo:sso` | phone | that session's `KEYCLOAK_IDENTITY`: every ITMO service; only for `self_hosted` clients |

Backend keeps no list of ITMO OIDC clients: any well-formed
`itmo:refresh:<oidcClient>` may be registered, and the app decides which it
knows (an unknown one is «Недоступно в этой версии» there). Backend never sees
an ITMO credential: the phone seals the ITMO grants it made into the bundle,
and Backend keeps only the list of their ids on the connection (`itmoGrants`),
a label it cannot verify. `widgets:*` and `identity` are the Widgets grants: a
connection needs at least one of them.

### Scopes

`ConnectionScope` is a request enum with the wire values below; a new scope goes
into new fields or routes only. Requests send scope ids; answers carry them as
[`ScopeInfo`](#scope-texts).

| Scope | Events | Routes |
|---|---|---|
| any | - | [client routes](#client-routes), `GET /api/app/**` |
| `sport` | `SPORT_FREE_SIGN_LESSONS_PAYLOAD`, `SPORT_AUTO_SIGN_LESSONS_PAYLOAD` | `GET /api/sport/{auto,free}-sign/entry/my`, `POST /api/sport/{auto,free}-sign/lesson/{lessonId}/{mark-satisfied,cancel}`, `POST /api/sport/sign/sync` |
| `friends:read` | historical `FRIENDSHIP_EVENT_PAYLOAD` only | `GET /api/friends` |
| `schedule:write` | - | `POST /api/schedule/lessons/sync` |
| `reviews:read` | - | `GET /api/teachers/{isu}/reviews`, `GET /api/teachers/summary-levels` |
| `links:read` | - | `GET /api/subjects/{subjectId}/links` |
| `sport:queue` | - | `GET /api/sport/auto-sign/limits`, `POST /api/sport/{auto,free}-sign/entry/create`, `GET /api/sport/{auto,free}-sign/entry/my`, `POST /api/sport/{auto,free}-sign/entry/{id}/cancel` |
| `user` | - | every route but the client routes of other types and the phone-only routes below; admin and moderation by role |
| `watch:schedule`, `watch:marks`, `watch:bars`, `watch:qr` | - | `POST /api/client/signals` for the corresponding kind; only `watch:marks` allows `GET /api/client/sheets` ([watch list](#watch-list)) |

### Watch grants

Only the active, enabled, self-hosted `itmo-widgets-agent` may hold these grants.
The registry is **not seeded** with them. Existing connections acquire nothing
on registration, client upgrade or renewal. The synthetic protocol-2 preview is
`openPairingWatch`.

- Request explicit `widgets:watch:<source>` grants in a protocol-2 CONNECT.
  A watch grant is always optional. The phone may preselect schedule, marks
  and QR for a new connection. Neither protocol-1 defaults nor explicit
  protocol-1 scopes can request any watch access.
- The phone must send `?protocol=2&watch=1` on open and `?watch=1` on approve.
  Without the capability a watch CONNECT returns 409 `update_required`, even
  to earlier protocol-2 phones that automatically select optional grants.
  The capability is not consent: approval must still name each chosen grant.
- `GET /api/users/me/devices` and `PUT /api/users/me/connections/{id}/scopes`
  without `?watch=1` hide watch scopes. Such PUTs preserve existing watch
  grants and cannot add them (409). All edits preserve unknown stored scopes.
  A watch-aware phone sees saved choices even while the agent is paused
  or its sign-in has expired. It can keep or remove them; adding a choice
  requires the app bearer, current grants and a live sign-in.
  Agent claim and `GET /api/client/me` include eligible watch scopes.
- Schedule, My ITMO grades and pass changes need the My ITMO refresh grant.
  BARS requires separately selected `itmo:sso`; neither it nor BARS
  may be required or on by default for the agent. Closing the ITMO session,
  reporting it closed or replacing it without SSO revokes `watch:bars`.
  Reporting `ok` again cannot restore the scope.
- One grade permission (`watch:marks`) covers My ITMO grades and the inputs
  to a connected sheet. The app syncs verified choices automatically when
  an agent is connected. No separate switch or confirmation is needed.
  Storage is not an agent grant: an older sport-only pairing cannot read
  the settings. Revoke grade access to stop both checks by this agent.

### Scope texts

Every answer that lists scopes carries their texts. Watch scopes are only
shown to clients that [negotiate support](#watch-grants) or to the agent
itself:

```
ScopeInfo {id: ConnectionScope, title: string, description: string}
ScopeGrant {scope: ScopeInfo, granted: boolean}
```

`PairingPreview.requestedScopes` is `ScopeInfo[]`; `ConnectionInfo.scopes` is
`ScopeGrant[]` with every scope the client's registry entry allows, granted or
not, in registry order (then any the connection holds that the entry dropped).
The `identity` grant's title and description in a preview come from the same
place: «Имя и номер ИСУ» / «Ваши ФИО и номер ИСУ, один раз при подключении».
Texts follow the request's `Accept-Language`
(`internal/feature/connections/texts.go`): `ru` has every text, `en`
only those of `identity` and watch grants; a missing language, any other one and any text `en`
lacks are answered in Russian. Clients use `id` only
to send a choice back.

Phone-only routes take the app's ITMO.ID bearer alone: `/api/users/me/pair/**`,
`PUT /api/users/me/consent`, `PUT /api/users/me/id-token`, `/api/device/**`,
`POST /api/users/me/connections/{id}/itmo-ended`,
`/api/users/me/connections/{id}/itmo-delivery` and its subpaths,
`POST /api/users/me/connections/{id}/itmo-closed`, `POST /api/sport/attempts/report`,
`/api/sheets/connections` and its subpaths, and widening scopes. Any other
connection request is 403 `access_denied` before a handler runs
(`internal/feature/connections/policy.go`). A path has one spelling: with a
letter or a slash percent-encoded (`/api/%64evice/...`) it is a 404 before any
rule looks at it, so the rules and the router always judge the same path.

### The `client_session` rule

An ITMO.ID bearer whose `sid` was ever minted for a client of the same person
gets 403 `client_session` until an hour after the session's `expiresAt`: a client calls Backend only with its connection token, so it
cannot skip its scopes with the ITMO token it already holds. `/api/app/**`
stays reachable anonymously. A client that signs in by itself (env credentials
in `itmo-mcp`) has an unknown `sid` and is the user as before.

Disconnecting the client, taking its access back, a renewal, the phone's report
that the session ended and the deletion of the account do not lift the rule: an
access token issued before stays valid at ITMO.ID for up to half an hour, and a
session the phone failed to close lives on. As the phone's own token it could
pair a new browser. `connection_client_sessions` holds the SHA-256 of
`<sid>:<ISU>` and the end, nothing else; the ISU number in the hash means that a
`sid` somebody claims in an approval never locks another person out.

## Connection tokens

- Format `iwc_` + 43 base64url characters (32 random bytes), minted at the
  claim of a `CONNECT` pairing. Backend stores only the SHA-256.
- An agent and an MCP server send `Authorization: Bearer iwc_…`; such a bearer
  is never checked as an ITMO.ID token. The web gets the token only as the
  cookie `iw_client=<iwc_…>; Path=/api; Max-Age=400 days; HttpOnly; Secure;
  SameSite=Strict`; the token never reaches JavaScript. The cookie is read only
  on requests without an `Authorization` header. A web token in the header and
  any other token in the cookie are unknown tokens: 401.
- Cookie requests other than `GET` and `HEAD` need `X-Web-Request: 1`, else 403
  `csrf`. The pairing routes under `/api/pair/challenges` ignore every
  credential.
- A token is independent of ITMO: it keeps working while the client's ITMO
  session is closed and dies only on revoke. A web connection ends after 30
  days without a request (`WEB_CONNECTION_IDLE`); agent and MCP
  tokens have no idle limit. Revocation is immediate.

### The SSO cookie

`iw_client` stays on `/api`. The site's [web services](services.md) need to know
the visitor on every path, so a web connection has a second cookie:
`iw_sso=<iws_...>; Path=/; Max-Age=400 days; HttpOnly; Secure; SameSite=Lax`,
where the value is `iws_` + 43 base64url characters. Backend stores only the
SHA-256.

- It only names the visitor to [`GET /internal/authz`](services.md#what-the-proxy-asks).
  No `/api` route accepts it, and the reverse proxy takes it out before a request
  reaches a service.
- It comes with `iw_client` at the claim of a new web connection, and `POST
  /api/client/sso` gives it to a browser that has none: one connected before the
  cookie existed, or one that lost it. That route keeps a valid cookie of the
  same connection and renews its age. Other clients get 403 `access_denied`.
- It dies with the connection: `DELETE /api/client/self` clears both cookies, and
  a revoked or idle connection names nobody at once. Opening a service counts as
  a use of the connection.
- At most 5 per connection; the oldest goes.

### Fresh approval for admin routes

`/api/admin/**` and `/api/moderation/**` take a web connection only within 30
days of its last phone approval (`approvedAt`,
`WEB_ADMIN_MAX_AGE`), else 401 `reauth_required` before any
handler runs. The web then creates a `RENEW` challenge
(`POST /api/client/pair/renew`), the phone approves it, and `approvedAt` moves.
`DELETE /api/users/me` from the web takes an approval within 10 minutes, the
same way (`ACCOUNT_RECENT_AUTH`).

### Answers a client must handle

| Status, code | Meaning | Client does |
|---|---|---|
| 401 `unauthorized` | token unknown or revoked | end its own ITMO session if it can, wipe everything, stop |
| 401 `reauth_required` | web: approval too old for admin routes | show a `RENEW` QR |
| 401 `invalid_client` | a confidential client's assertion is missing or does not hold (create, renewal, claim) | fix its key or clock; never retry the same assertion |
| 409 `identity_unavailable` | the request asks for `identity` and this Backend has no signing key | pair without it, or not at all |
| 403 `permission_denied` | the client type is off for the user or globally | keep everything, retry about hourly |
| 403 `access_denied` | route or scope not allowed | a bug in the client; do not retry the call |
| 429 `rate_limited` | over the limit of the connection or of the person | back off at least 10 s |

Rate limits per agent or MCP connection, in memory per instance:
`GET /api/client/events` 120 per minute, every other route 60 per minute. A
person's app and browsers share 600 requests per minute. Reading people has
[hourly limits](friendships.md#limits).

## Pairing

The client makes an X25519 key pair (`pk`, `sk`) and a secret `s` and shows
`https://<host>/pair#1.<CODE>.<pk>.<s>` as a QR and a link; `pk` and `s` never
reach Backend. Backend gets the key commitment
`SHA-256("iw-pair-commit-v1" || pk || s)` (32 bytes) and returns it to the
phone, which checks it against the scanned link. There is no code to compare
on both screens: approval on the phone is one tap behind the screen lock, and
the push after a new connection (below) tells every device. The bundle for
an agent or MCP is HPKE (X25519, HKDF-SHA256, ChaCha20-Poly1305) to `pk` with
`info = "itmo-widgets pair v1" || 0x00 || challengeId || kind`; its plaintext is
`PairingBundle {v: 1, challengeId, kind, isu, issuedAt, itmo: {sid, expiresAt,
refreshToken, refreshExpiresAt}}` for [protocol 1](#protocol-2) and the v2
bundle of ITMO.Widgets ADR 0040 (`{v: 2, ..., clientId, itmo: {sid, expiresAt,
items: [{grant, value, expiresAt}]}}`, the granted `itmo:*` ids in request
order) for protocol 2; Backend relays either unread. Binary values on the wire are base64url
without padding: `keyCommitment` exactly 32 bytes, `sealedBundle` 48 bytes to
16 KiB.

The claim is proven by `claimSecret`, a random secret Backend returns once at
creation and stores as SHA-256. It is never in the QR: whoever sees the QR
knows `s`, so `s` cannot prove that the claimer is the client.

### Routes

| Route | Auth | Body | Data |
|---|---|---|---|
| `POST /api/pair/challenges` | anonymous | `CreateChallengeRequest {kind: "CONNECT", client?, clientId?, keyCommitment, name, version?, platform?, scopes?, grants?, clientAssertion?}` | `CreatedChallenge {challengeId, code, claimSecret, expiresAt}` |
| `POST /api/client/pair/renew` | connection | `RenewChallengeRequest {keyCommitment, grants?, clientAssertion?}` | `CreatedChallenge`, kind `RENEW` |
| `POST /api/users/me/pair/{code}/open?protocol=` | app bearer | - | `PairingPreview` |
| `POST /api/users/me/pair/{challengeId}/approve` | app bearer | `ApprovePairingRequest {sealedBundle, scopes, itmo: {sid, expiresAt}, granted?}`, every key nullable | `ApprovedPairing {connectionId}` |
| `POST /api/pair/challenges/{challengeId}/claim` | anonymous | `ClaimPairingRequest {claimSecret, clientAssertion?}` | `PairingClaimResponse` |
| `GET /api/pair/jwks` | anonymous | - | `Jwks`, bare (no `ApiResponse`), see [identity](#identity) |

```
GrantRequest {id: string, required?: boolean}
PairingPreview {challengeId, kind: "CONNECT"|"RENEW", client, name, version?, platform?,
                requestedScopes: ScopeInfo[], keyCommitment, connectionId?, expiresAt,
                protocol?: 1|2, app?: ClientAppInfo, grants?: PairingGrant[]}
ClientAppInfo {id, name, homepage: string|null, iconUrl: string|null, deployment: "self_hosted"|"hosted", verified: boolean,
               returnUrl: string|null}
PairingGrant {id, required: boolean, title: string|null, description: string|null, purpose: string|null, granted: boolean|null}
PairingClaimResponse {status: "PENDING"|"OPENED"|"CLAIMED", token?, connection?: ConnectionInfo, sealedBundle?, identity?}
```

`clientAssertion` is required from a [confidential](#confidential-clients)
client on create, renewal and claim (missing or invalid: 401
`invalid_client`) and forbidden for a public one (400).

- Create: `name` 1-60 characters, `version` at most 40, `platform` at most 16
  (`linux`, `macos`, `windows` by convention), trimmed, no control characters.
  Exactly one of `client` (a kind: its seeded registry entry; `app` has none)
  and `clientId` (an active registry entry; unknown is 400, suspended 403
  `permission_denied`); a confidential entry's assertion is checked right
  after. `scopes` and `grants` exclude each other. Without `grants`: `scopes`
  within the entry's `widgets:*` grants, absent or empty means those on by
  default (the web asks for `user`), plus for an agent or MCP server
  `itmo:refresh:student-personal-cabinet` as required, and for an `app` entry
  every other grant of it that is required or on by default. With `grants`:
  see [protocol 2](#protocol-2). At least one `widgets:*` grant or `identity`
  is requested (after the required ones are added); a request holding
  `identity` while Backend has no signing key is 409 `identity_unavailable`.
  Only `CONNECT` is created here.
- Renew: name, version, platform and scopes are the connection's. Without
  `grants`, an agent or MCP server asks for the refresh grant (protocol 1: the
  v1 bundle carries only the refresh token) and the web for no ITMO grant; a
  renewal with `grants` asks for those ITMO grants and `identity`. A client
  that gets ITMO grants gets a new ITMO session; every renewal moves the
  approval.
- Open: the first account that opens a code owns it; anyone else gets 404, the
  owner may open it again. `protocol` is the highest pairing protocol the app
  knows: a protocol-2 challenge opened without `protocol=2` is 409
  `update_required` and stays unopened; a protocol-1 challenge answers the
  protocol-1 preview byte for byte without it, and with `protocol=2` also
  `protocol`, `app` and `grants` ([below](#protocol-2)). Opening extends the
  challenge to 10 minutes after the first open. `CONNECT` needs the client kind
  on, its entry active and, for the client of a closed
  [web service](services.md#a-services-client-app), a role in that service (else
  403 `permission_denied`), and a free slot of the entry (409
  `business_rule_violation`); `RENEW` only the live connection's
  owner (else 404). Both are checked again at approval.
- Approve: only the opener; a repeated approval returns the same
  `connectionId`. Protocol 1: `granted` null; `sealedBundle` and `itmo` are
  required for `agent` and `mcp` and forbidden for `web`; `scopes` only on
  `CONNECT`, a non-empty subset of `requestedScopes`, absent keeps them all.
  Protocol 2: see [below](#protocol-2). `itmo.sid` 1-64 characters of
  `[A-Za-z0-9._:-]`, `itmo.expiresAt` in the future and within 91 days.
  `CONNECT` creates the connection (its token comes at the claim) with its
  `itmoGrants`; `RENEW` moves `approvedAt` and, when ITMO grants were sealed,
  replaces the connection's `sid`, `expiresAt` and `itmoGrants`. Violations
  are 400 `invalid_request_data`.
- Claim: about every 2 seconds, at most once a second per challenge (429).
  202 with `PENDING` until opened, `OPENED` until approved; then exactly one
  call gets 200 `CLAIMED`, which marks the challenge claimed and deletes the
  bundle in one statement: `connection`, `token` for a new connection other
  than the web's, `sealedBundle` when the phone sealed ITMO grants, `identity`
  when this approval granted it ([identity](#identity)). A new web connection
  gets the token as the `iw_client` cookie instead, and `iw_sso` with it. A confidential client's
  assertion is checked against the challenge's client before the claim secret.
  A wrong claim secret, an expired, already claimed or unknown challenge, and
  the renewal of a revoked connection are 404 `not_found`.
- Every claim of a `CONNECT` pushes `DEVICE_CONNECTED_PAYLOAD` to the owner's
  devices ([below](#after-a-new-connection)).

### Protocol 2

A challenge is protocol 2 when its request sent `grants` or names an entry of
kind `app`; every other challenge is protocol 1, as the released clients and
apps pair. Released apps open without `?protocol=2` and get 409
`update_required` for a protocol-2 challenge; the app that knows grants always
opens with `?protocol=2`.

- `grants` on create: each id a grant of the entry, at most once (400
  otherwise). `required` null keeps the entry's; `true` makes an optional grant
  required (except [watch grants](#watch-grants) and `itmo:sso` of any client,
  400 `invalid_request_data`: full ITMO.ID access is always the owner's own
  choice, and the app cannot offer one for a required grant); it never
  drops a required one. Every required grant of the entry missing from the
  list is added. Stored in registry order.
- `grants` on renew: only `itmo:*` ids and `identity` of the entry (400
  otherwise): the ITMO grants the client wants after the renewal, and
  `identity` to get it (again). Every required `itmo:*` grant of the entry is
  added; `identity` only when asked for. A renewal of an `app` connection
  without `grants` asks for its current `itmoGrants`, or the refresh grant when
  it has none.
- Preview with `?protocol=2`: `protocol`; `app` (`verified` is true for a
  confidential entry, which proved itself at create; `returnUrl` from the
  registry, never from the link or the client's request); `grants`, the
  requested ones in registry order. `title` and `description` are Backend's
  [texts](#scope-texts) of a `widgets:*` grant and of `identity`, and null for
  `itmo:*` (the app owns those texts and their warnings); `purpose` comes from
  the registry; `granted` only on a `RENEW` and only for an ITMO grant or
  `identity`: whether the connection already holds it, else null. `client`
  stays the kind and `requestedScopes` the `widgets:*` part (empty for a
  connection asking for `identity` alone).
- Approve: `granted` (the grant ids the user chose) is required and `scopes`
  null. `granted` is a subset of the requested ids holding every required one
  and, for `CONNECT`, at least one `widgets:*` grant or `identity`.
  `sealedBundle` and `itmo` are required iff `granted` has an `itmo:*` id,
  forbidden otherwise; `identity` needs no bundle. The connection's scopes are
  the `widgets:*` part (`CONNECT` only; empty with `identity` alone), its
  `itmoGrants` the `itmo:*` part, and `identity` in `granted` sets
  `ConnectionInfo.identity` (a `RENEW` may add it, never remove it). A `RENEW`
  approved without an ITMO grant keeps the session and ITMO grants it had.
- A connection without scopes keeps its token: it reaches the
  [client routes](#client-routes) like any connection, and every scoped route
  answers it 403 `access_denied`.

### Confidential clients

A `confidential` entry proves itself on every create, renewal and claim with
`clientAssertion`, a compact JWS signed with one of the entry's keys:

```
header {"alg": "EdDSA", "kid": "<kid>", "typ": "JWT"}
claims {"iss": clientId, "sub": clientId, "aud": "<audience>", "jti": "<1-128 characters>", "iat": <s>, "exp": <s>}
```

- `<audience>` is `Connections.Audience`, a fixed value in `internal/platform/config`
  (`https://widgets.alllexey.dev`, the dev server too: keys and `jti` are per
  database anyway).
- It holds when `alg` is `EdDSA`, `kid` is a key of that entry and the Ed25519
  signature verifies with it; `iss` and `sub` are the client id; `aud` is the
  audience or an array holding it; `iat` and `exp` are integers with
  `iat < exp <= iat + 60`; `iat - 30 s <= now <= exp + 30 s`; and `jti` is new
  for that client. Backend records the `jti` until `exp + 30 s` (the pairing
  expiry job deletes it after), so an assertion works once: a client makes a
  new one for every call, every claim poll included. The token is at most 4096
  characters; `typ` is not checked.
- A missing or failing assertion is 401 `invalid_client` with no detail of
  which check failed; Backend logs the failed check with the client id, never
  the token. A public entry sending one is 400.
- The claim checks the assertion against the challenge's client before the
  claim secret: a leaked claim secret alone claims nothing.

### Identity

The `identity` grant hands the client a JWT Backend signs, once at the claim:

```
header {"alg": "EdDSA", "kid": "<key id>", "typ": "JWT"}
claims {"iss": "<audience>", "aud": clientId, "sub": "<isu>", "isu": <int>, "name": "<name>", "cid": "<connectionId>",
        "jti": "<uuid>", "iat": <s>, "exp": <iat + 300>}
```

- `PairingClaimResponse.identity` carries it when the connection holds
  `identity` and the approval being claimed granted it (a `CONNECT`, or a
  `RENEW` that asked for it); otherwise null. `name` is the user's name as
  Backend keeps it («Фамилия Имя» from the ID token, or its `name`) and is left
  out when Backend has none. The token is never logged.
- The client checks it against `GET /api/pair/jwks` (anonymous, any credential
  ignored, `Cache-Control: public, max-age=3600`), the bare JWKS:
  `{"keys": [{"kty": "OKP", "crv": "Ed25519", "x": "<base64url>", "kid": "<key id>", "use": "sig", "alg": "EdDSA"}]}`.
- The key is `CONNECTIONS_IDENTITY_KEY` (base64 of a PKCS#8 Ed25519 private
  key) with `CONNECTIONS_IDENTITY_KEY_ID` (default `identity-1`). Without a key identity is unavailable: the JWKS is
  `{"keys": []}`, a create or renewal asking for `identity` is 409
  `identity_unavailable`, and nothing else changes (the registry may still list
  it). A key that is set but malformed stops the start.

### Lifetimes and limits

- A code lives 2 minutes until opened, then 10 minutes after the first open.
  An approval may be claimed up to 1 minute after `expiresAt`. A scheduler
  expires challenges every minute, deletes bundles past that grace and rows
  older than a day.
- An approval nobody claimed is revoked after 15 minutes; it keeps its `sid`
  so the phone can end that session.
- Creation: at most 10 unclaimed challenges per client address per 10 minutes;
  renewals at most 10 per connection per hour. Opens: 30 per user per 10
  minutes, `not_found` answers included. Approvals: 20 per user per hour. Over
  a limit is 429 `rate_limited`.

### After a new connection

| Type | Payload | Android expires | iOS alert |
|---|---|---|---|
| `DEVICE_CONNECTED_PAYLOAD` | `connectionId: uuid`, `client: string`, `name: string`, `connectedAt: instant` | 12 h after `connectedAt` | `title-loc-key` `notification_device_connected_title`, `loc-key` `notification_device_connected_agent` (`loc-args`: name; agent and MCP) or `notification_device_connected_web` (none), collapse `connection-<connectionId>`, thread `connections`, `active` |

`client` may gain values; clients show an unknown one as a generic device.
Released apps log and drop the unknown type.

## Client routes

The optional [session delivery pilot](session-delivery.md) has separate
agent and phone routes. It is off by default.

| Route | Clients | Body | Data |
|---|---|---|---|
| `GET /api/client/me` | any | - | `ClientMe {isu, name, pictureUrl, groups, roles, connection: ConnectionInfo}` |
| `GET /api/client/events?after=&wait=&itmo=` | `agent` | - | `ClientEventsPage`, see [events](#events) |
| `GET /api/client/sheets` | `itmo-widgets-agent` with `watch:marks` | - | `List<WatchedSheet>`, see [watch list](#watch-list) |
| `POST /api/client/signals` | `itmo-widgets-agent` | `ClientSignalsRequest {kinds: CheckKind[]}` | `{}`, see [check signals](#check-signals) |
| `PUT /api/client/status` | `agent`, `mcp` | `ClientStatusRequest {itmo: "ok"\|"closed"\|"none", version?}` | `{}` |
| `POST /api/client/sport/attempts/rejected` | self-hosted `itmo-widgets-agent` with `sport` | `SportRejectedAttemptRequest {attempt, lessonId}` | `{}`; [agent refusals](sport-automation.md#agent-refusals) |
| `POST /api/client/pair/renew` | any | `RenewChallengeRequest {keyCommitment, grants?, clientAssertion?}` | `CreatedChallenge` |
| `POST /api/client/sso` | `web` | - | `{}`; sets the [`iw_sso` cookie](#the-sso-cookie) |
| `DELETE /api/client/self` | any | - | `{}`; clears the `iw_client` and `iw_sso` cookies |

The app's bearer gets 403 `access_denied` on every client route. `DELETE
/api/client/self` is the client's `unpair` and the web's `Выйти`: the same
revocation as in the app, so a second call is 401. It works with the client type
off. `PUT /api/client/status` stores the ITMO session state at once (an MCP
server reports `closed` on `invalid_grant Session not active`).

### Watch list

The sheet choice belongs to the account, not a particular agent. On startup
and before checking sheets each agent reads `GET /api/client/sheets` without
parameters. There is no change stream, write operation or acknowledgement
for settings. No new status or timestamp on the devices page is needed.
After a long offline interval the latest answer replaces all older plans.

The caller must be the same active, claimed, self-hosted agent as for a
sheet signal. Require the current registry and connection grant for
grades, and the agent's own live My ITMO session. Missing access or a
missing provider means 403, not an empty plan. Stop checking and discard remembered sheet fingerprints on
revocation. A transient failure never means that a sheet was removed.

Each `WatchedSheet` has only `sheetId` and `cells`. Each cell has the
numeric `gid`, zero-based `column` and hexadecimal `headerHash`. The list
contains deduplicated references of the chosen total only, not a separate
official total, arithmetic constants, formulas, subjects, row identifiers,
names or readings. The agent locates one unambiguous row by its own ISU and
verifies headers before comparing. New cells establish a baseline. No
notification is sent for a settings change alone. The server does not
retain a per-agent copy and the answer carries `Cache-Control: private, no-store`.

### Check signals

`POST /api/client/signals` asks the owner's devices to recheck one or
more sources. Send the agent's connection bearer and a JSON body such as
`{"kinds":["marks","qr"]}`. Send **only** the source names, never a hash,
score, URL, pass, credential or other content. Backend learns which kinds
changed and when, not what changed. It writes no signal or event to the
database. Ordinary connection accounting still applies.

The route is gated: the [watch grants](#watch-grants) are not seeded.
Existing connections acquire no new rights. The phone, web,
MCP and even another registered agent cannot use it. It requires the
enabled, active, self-hosted `itmo-widgets-agent` and a claimed, unrevoked
connection. For **every** kind both the current registry and the connection
must allow the grant (`widgets:watch:marks` in the registry, `watch:marks`
on the connection, for example). ITMO grants must also be present on both
sides and require a live, unexpired session in state `ok`.

| Kinds | Scope per kind | Extra grant |
|---|---|---|
| `schedule`, `marks`, `qr` | `watch:schedule`, `watch:marks`, `watch:qr` | `itmo:refresh:student-personal-cabinet` |
| `bars` | `watch:bars` | `itmo:sso` |
| `sheets` | `watch:marks` | `itmo:refresh:student-personal-cabinet` |

- One to five names, lowercase. Duplicates count towards the size limit
  and are then removed in order. A bad body (400) or any missing permission
  (403) rejects the whole batch before consuming signal limits or pushing.
- In addition to the normal connection limit, only one request per
  connection and kind in 60 seconds. A limited kind rejects the whole
  batch (429) without spending another kind's allowance. For the same
  owner and kind, a second agent within those 60 seconds gets success
  but only new kinds are forwarded. Both windows are process-local and
  reset on restart.
- Success (200, `data: {}`) means accepted, not delivered. The
  [background push](notifications.md#background-checks) is best effort,
  even with no eligible devices. A failure before dispatch (500) releases
  the reservations for a retry. A per-device FCM failure does not retry
  a partially delivered batch. Phones keep their periodic checks.

## Devices

«Устройства» in the app and the lost-phone path on the web.

| Route | Auth | Body | Data |
|---|---|---|---|
| `GET /api/users/me/devices` | app bearer or web | - | `UserDevices {connections: ConnectionInfo[], installs: InstallInfo[]}` |
| `PUT /api/users/me/connections/{id}/scopes` | app bearer or web | `UpdateScopesRequest {scopes}` | `ConnectionInfo` |
| `POST /api/users/me/connections/{id}/revoke` | app bearer or web | - | `{}` |
| `POST /api/users/me/connections/{id}/itmo-ended` | app bearer | - | `{}` |
| `POST /api/users/me/connections/{id}/itmo-closed` | app bearer | - | `{}` |
| `POST /api/users/me/installs/{instanceId}/sign-out` | app bearer or web | - | `{}` |

```
ConnectionInfo {id, client, name, version?, platform?, scopes: ScopeGrant[], createdAt, approvedAt,
                lastUsedAt?, live: boolean, itmo?: {sid, expiresAt}, itmoStatus: "ok"|"closed"|"none", revokedAt?,
                clientId: string, app: ClientAppInfo, itmoGrants: string[], identity: boolean}
InstallInfo {instanceId, platform: "ANDROID"|"IOS", deviceName?, os?, version, firstSeenAt, lastSeenAt,
             pushEnabled: boolean, signedOutAt?, sid?, current: boolean}
```

- `connections`: live claimed connections and revoked ones whose ITMO session
  the phone has not ended yet (`revokedAt` set), most recently used first. The
  app hides revoked rows and ends their sessions (below). `lastUsedAt` is the
  last request or poll (written at most every 5 minutes or once a minute);
  `live` per [events](#events); `itmo` null for the web.
- `installs`: the user's app installs from [client statistics](clients.md),
  most recently seen first, joined by install id with the device registration
  that named the same install in `X-Client` (`deviceName`, `pushEnabled`: a
  push token and, on iOS, alerts allowed). `sid` is the install's ITMO.ID
  session from its last `PUT /api/users/me/id-token`; `current` is the calling
  install (`X-Client` `install` of the app's bearer). `signedOutAt` is when
  install sign-out (below) last dropped this install's push registration; null
  for an install that never lost one this way, and cleared when the install
  registers a push token again (`POST /api/device/register-device` naming it
  in `X-Client`).
  So `pushEnabled: false` with `signedOutAt` is "notifications were turned off
  from another device", without it "never turned on".
- Scopes: narrowing applies at once from the app and the web; widening only
  from the app (the web gets 403 `permission_denied`); always non-empty and
  within the client's allowed set (400). The web's scope is fixed. A
  connection that holds no scope (`identity` alone) has nothing to change:
  400.
- Revoke ends Backend access at once and the connection's pending renewals. It
  does not end the client's ITMO session: the phone ends it with its own
  `profile` token right after, or later, and reports
  `POST /api/users/me/connections/{id}/itmo-ended`, after which Backend forgets
  the `sid` (409 on a connection that is still live). Backend also forgets it at
  `expiresAt`. The client ends its own session on its next 401.
- «Забрать доступ к ИТМО»: the phone ends a live connection's ITMO session
  itself and reports `POST /api/users/me/connections/{id}/itmo-closed`; Backend
  sets `itmoStatus` to `closed`, empties `itmoGrants` and forgets the `sid` and
  `expiresAt`. The connection and all scopes except `watch:bars` stay;
  a renewal can bring ITMO grants back. 404 for an unknown or another user's connection, 409 for a revoked one;
  repeating it is a no-op.
- Install sign-out drops the push registration of another install of the
  caller and sets its `signedOutAt` (400 for the calling install, 404 for an
  unknown one); for an install that has no registration it changes nothing.
  The phone ends that install's ITMO session itself. It does not
  hold against that phone: when its app registers again (on sign-in and on
  enabling services), the registration and the pushes are back and
  `signedOutAt` is null.
- Unknown and foreign ids are 404 everywhere.

## Events

`GET /api/client/events?after=<long>&wait=<seconds>&itmo=<ok|closed|none>`
(agent only)

| Parameter | Default | Rule |
|---|---|---|
| `after` | `0` | the last `seq` the agent handled; at least 0 |
| `wait` | `0` | seconds to wait for an event, clamped to 0-30 |
| `itmo` | `none` | `ok` only while the agent's ITMO session refreshes; `closed` after `invalid_grant Session not active` |

A negative `after` or another `itmo` value is 400 `invalid_request_data`.

```
ClientEventsPage {events: ClientEvent[], nextCursor: long, hasMore: boolean, gap: boolean}
ClientEvent {seq: long, id: string, type: string, occurredAt: instant, expiresAt: instant, payload: object}
```

- `seq` is the user's own gap-free sequence, shared by all their agents.
  `events` holds events with `seq > after` whose type the agent's scopes allow,
  oldest first, at most 100; `hasMore` says more are waiting. `nextCursor` is
  the `after` of the next poll, past events of other scopes.
- With nothing there the poll waits up to `wait` seconds and returns as soon as
  an event is appended, or with an empty page. A second poll of the same agent
  ends the waiting one with an empty page. Clients set an HTTP read timeout of
  at least `wait + 15` s.
- `gap: true`: events after `after` were dropped by retention or `after` is
  ahead of the stream; the agent resyncs from REST (`entry/my`) and continues
  from `nextCursor`.
- `type` and `payload` are the `{type, payload}` envelope of the same push
  ([notifications](notifications.md)), nulls omitted. `id` is a stable
  idempotency key; delivery is at least once. `expiresAt` is the push's
  deadline, at most 7 days after `occurredAt`. Events are kept until then, at
  most the newest 1000 per user; ack is the next poll's `after`.
- Friend requests and acceptances no longer append events or advance a
  cursor. An agent with `friends:read` can still read older entries until
  normal retention removes them. The scope still permits `GET /api/friends`.
- Every poll is a heartbeat: the time (at most once a minute) and `itmo` (at
  once when it changes). An agent is **live** for a scope while it has the
  scope and polled within the liveness window (3 min, fixed in `internal/platform/config`); live for
  `sport` additionally needs the last `itmo=ok` and `AGENT_ENABLED` on. MCP servers
  and the web are never live.

### Who books a sport place

Backend reserves attempts as in [sport automation](sport-automation.md); one
executor gets each attempt:

- an owner with an agent live for `sport` when the attempt is reserved gets
  it as an event and **no** sport push; otherwise the devices get the push as
  before. The executor is recorded with the attempt
  ([attempt reports](sport-automation.md#attempt-reports));
- an attempt is reserved when the owner has a deliverable device **or** an agent
  live for `sport`;
- an agent whose ITMO session is closed or absent is not live for `sport`:
  attempts go back to the phone. An MCP server holding `sport:queue` never
  takes attempts.

The agent reports a booking with
`POST /api/sport/{auto,free}-sign/lesson/{lessonId}/mark-satisfied`. A
[refusal](sport-automation.md#agent-refusals) names one agent attempt;
older agents only cancel by lesson, which never sends a refusal notification.

### Agent booked push

When a connection's `mark-satisfied` call satisfies at least one waiting or
notified entry, Backend pushes to the owner's devices after commit:

| Type | Payload | Android expires | iOS alert |
|---|---|---|---|
| `SPORT_AGENT_BOOKED_PAYLOAD` | `sportLessons: List<SportLessonDto>` (the lesson), `agentName: string` (the connection's name) | lesson end | `title-loc-key` `notification_sport_success`, `loc-key` `notification_sport_lesson` (section, start), collapse `sport-booked-<lessonId>`, thread `sport`, `active` |

### Agent rejection push

Only a committed cancellation from the dedicated refusal route sends
`SPORT_AGENT_REJECTED_PAYLOAD` to the owner's devices. It contains the
catalog lesson only, not a reason, agent name or attempt key. The iOS alert
uses collapse `sport-rejected-<lessonId>`, thread `sport`, interruption
`active` and the [existing sport failure texts](notifications.md).

## Settings

Read by `internal/platform/config`; a setting without an environment variable
is a fixed value there.

| Environment variable | Default | Meaning |
|---|---|---|
| `AGENT_ENABLED` | `true` | agents for every enrolled user; off answers agents 403 `permission_denied` and routes every attempt to devices |
| `AGENT_DELIVERY_ENABLED` | `false` | [deferred session delivery](session-delivery.md) for a registered self-hosted agent |
| `MCP_ENABLED` | `true` | MCP servers for every enrolled user |
| - (liveness) | `3m` | an agent is live while it polled within this; more than a minute |
| - (max per client) | `5` | live connections per user and registry entry without its own `maxPerUser` |
| `WEB_CONNECTION_IDLE` | `30d` | a web connection unused this long ends |
| `WEB_ADMIN_MAX_AGE` | `30d` | the approval age up to which admin and moderation routes take a web connection |
| - (audience) | `https://widgets.alllexey.dev` | Backend's name: `aud` of client assertions, `iss` of identity tokens |
| `CONNECTIONS_IDENTITY_KEY` | empty | base64 of the PKCS#8 Ed25519 key identity tokens are signed with; empty: identity unavailable |
| `CONNECTIONS_IDENTITY_KEY_ID` | `identity-1` | its `kid`; a new key gets a new one |

Several instances: appends and the sequence are safe (row lock), retention is
idempotent. Wake-ups and rate limits are in memory per instance, and a
waiting poll also rechecks the user's sequence every 5 seconds, so an event
appended by another instance arrives at most that much later; the registry
cache reloads every minute, at once on the instance that wrote it.

## Deferred session storage

V47 stores one slot for the [session delivery pilot](session-delivery.md).
It grants no new access. The self-hosted public `itmo-widgets-agent`
must explicitly confirm keeping its latest protocol-2 ITMO pairing within two
minutes of the claim. A QR claim by itself never enables delivery. The pairing
marker stays on the connection after J8 removes the old challenge.

- The phone names its connection, pairing, exact approval and current delivery
  version (initially zero). Publishing increments the version, not the approval.
  Repeating an identical pending offer does not extend its lifetime. Only one
  sealed blob (48 to 16384 bytes) can wait, at most seven days and never past
  the proposed session's expiry. The agent reads it without consuming it.
- Only a matching agent acknowledgement moves the approval and switches
  the active session and ITMO grants. The phone must have approved the grants;
  they must still be allowed by the registry. A smaller grant set requires
  closing the old session first. Changing Widgets scopes is not a delivery.
- A cancellation, rejection, timeout, revocation, incompatible registry change, closing
  the current session or starting a QR renewal removes the pending blob without
  activating the proposed session. No pending delivery blocks disconnection.
- The unused session (old after acknowledgement, proposed after cancellation)
  remains reserved for phone-side logout until confirmed closed or expired.
  The [client session filter](#the-client_session-rule) covers both session ids.
  A new publish must wait for cleanup. A registered agent's QR renewal also
  needs the current session closed before approval and resets the pairing marker.
  The phone must identify the exact session it closed; a late report for an old
  session cannot close the replacement. Legacy pairings need no such marker.
- After cleanup the slot retains only the latest delivery id, version and phase
  on the connection. Retries reference the delivery id and version. Removing
  the account or connection erases the entire slot.

## Storage and privacy

- `connection_clients` and `connection_client_grants` (V39): the
  [registry](#registry); no user data. Since V40 `connection_clients.return_url`,
  `connection_client_keys` (public keys of confidential entries) and
  `connection_client_assertions` (the used assertion ids per entry until they
  expire).
- `connections` (V25): owner, client kind, name, version, platform, scopes,
  token hash, `created_at`, `approved_at`, `last_used_at`, `last_poll_at`,
  `revoked_at`, the client's ITMO session (`itmo_sid`, `itmo_expires_at`,
  `itmo_status`, `itmo_ended_at`); since V39 its registry entry (`client_id`,
  null only on a row the image before V39 wrote, read as the kind's seeded
  entry) and the ITMO grant ids sealed for the session (`itmo_grants`, never a
  credential); since V40 whether it was granted `identity`, and `scopes` may be
  empty. A revoked row keeps `itmo_sid` until the phone ends the session
  or it expires, then goes 90 days after revocation.
- `connection_client_sessions` (V49): the hashes of the
  [client session rule](#the-client_session-rule). Rows go only by expiry, with
  the hourly cleanup, also after the account is deleted.
- `sso_sessions` (V48): the hash of each `iw_sso` cookie, its connection and when
  it was made. Rows of a revoked connection go with the hourly cleanup.
- `connection_pair_challenges` (V25): the commitment, the claim secret's hash and the
  ciphertext until the claim; since V39 the registry entry (`client_id`), the
  requested grants (`requested_grants`, `[{id, required}]`, null on the previous
  image's rows: the protocol-1 mapping) and `protocol` (1 or 2). Rows go after
  a day.
- `connection_users` (the event sequence and the inert grant of the agent
  beta, `agent_access_granted_at`) and
  `connection_events` (the log above), V25.
- `client_installs.itmo_sid` (an install's session) and `push_devices.install_id`
  (V25), see [client statistics](clients.md).
- Everything but the hashes of `connection_client_sessions` is deleted with the
  account. Logs carry ids, kinds and client
  types only: never a token, claim secret, bundle, commitment, code, name or
  `sid`.
