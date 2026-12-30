# Friendships and public profiles

Wire changes follow the [compatibility rule](compatibility.md).

One row per unordered user pair in `friendships`, with `PENDING` (direction kept
as requester and addressee) or `ACCEPTED`. Accepted rows grant mutual
friendship; access still depends on each owner's audiences
([privacy](privacy.md)). Blocking is not implemented: `BLOCKED` is reserved in
the contract and never produced.

## Routes

All routes require authentication; identity comes from the authenticated UUID.
Responses use the `ApiResponse<T>` envelope.

| Route | Response data |
|---|---|
| `POST /api/friends/{isu}/request` | updated `UserProfile` |
| `POST /api/friends/{isu}/accept` | updated `UserProfile` |
| `POST /api/friends/{isu}/reject` | updated `UserProfile` |
| `POST /api/friends/{isu}/cancel` | updated `UserProfile` |
| `DELETE /api/friends/{isu}` | updated `UserProfile` |
| `GET /api/friends` | `List<UserProfile>` |
| `GET /api/friends/requests/incoming` | `List<UserProfile>` |
| `GET /api/friends/requests/outgoing` | `List<UserProfile>` |
| `GET /api/users/{isu}/friends` | `List<UserProfile>` (accepted only, audience enforced) |
| `GET /api/users/{isu}` | `UserProfile` |
| `POST /api/users/lookup` | `UserLookupResponse` |
| `GET /api/users/me/data` | own `UserData`, all capabilities `true` |
| `PUT /api/users/me/id-token` | `String`; body `IdTokenRequest {idToken}` |

### Limits

A person may ask `POST /api/users/lookup` about 5000 ISU numbers an hour and read
600 profiles and friends lists (`GET /api/users/{isu}` and
`GET /api/users/{isu}/friends` together); over that is 429 `rate_limited`. The
app and the browsers of one person share the allowance, an hour starts on the
UTC hour, and the counts live in the memory of the instance.

`PUT /api/users/me/id-token` takes the caller's ITMO.ID id token, verifies it
with the same issuer and keys as the access token, and stores its `name`,
`family_name`, `given_name`, `picture`, `email`, `gender`, the day and month of
`birthdate` and groups on the caller's account; `email` stays with the owner
(no response carries it), `gender`, `familyName` and `givenName` are public in
`UserData`, and `birthday` reaches only the owner and the friends the owner
shares it with ([birthday](privacy.md#birthday)). ITMO.ID's
`name` lacks one of the three parts, so with both `family_name` and
`given_name` the stored name is «family_name given_name». An id token of another ISU is 409 `business_rule_violation`, one that does not
verify (expired, most often) 400 `invalid_request_data`; 500 means Backend could not read the realm's keys. The token
itself is not stored.

Friend actions have no body. `UserProfile` is exactly `user: UserData` (ISU, name,
picture, groups, viewer capabilities, the birthday when the viewer may see it), `relationship: RelationshipState`
(`NONE`, `OUTGOING`, `INCOMING`, `FRIENDS`, `BLOCKED`) relative to the viewer,
and `requestedAt`: when the pending request between the viewer and this user
was sent (ISO-8601 UTC, the row's `created_at`), set only for `OUTGOING` and
`INCOMING` and `null` otherwise, in every route that returns a `UserProfile`.
A self profile is `NONE` with all capabilities. Friend lists require
`canViewFriends`; denied requests read no friendships and return 403. Each
listed profile is relative to the authenticated viewer, not the list owner.
Pending requests are never included. Invalid ISUs return 400, unknown owners 404.

What the caller's friends have on a day, with their lessons, is one read of the
schedule: `GET /api/schedule/friends?date=` ([schedule](schedule.md#reads)),
in the order of `GET /api/friends` and bounded by each friend's schedule
audience.

Lookup accepts `{"isus":[...]}` with up to 50 positive integers before
deduplication; invalid input is HTTP 400, an empty list returns `{"users":[]}`.
Unknown ISUs are omitted, no account is created, first-occurrence order is kept.
Name search belongs to MyITMO, not Backend, and there is no rate limiter
(Android decision 0006).

## Study groups

`UserData.groups` are the groups stored from the user's last ID-token sync
(`PUT /api/users/me/id-token`, sent when they use the app), highest course first
and then by name: the ID token lists every group the student ever had. Backend
does not ask My ITMO for groups while answering, so a friend's new group shows up
after they next open the app.

Stored `user_study_groups` and the wire shape remain unchanged; FCM payloads carry no
groups.

## Transitions

| Viewer's state | Request | Accept | Reject | Cancel | Remove |
|---|---|---|---|---|---|
| NONE | OUTGOING | 409 | NONE | NONE | NONE |
| OUTGOING | OUTGOING | 409 | 409 | NONE | 409 |
| INCOMING | FRIENDS | FRIENDS | NONE | 409 | 409 |
| FRIENDS | FRIENDS | FRIENDS | 409 | 409 | NONE |

A crossed request accepts immediately. Retries preserve the row and its
`requestedAt`; reject, cancel and remove delete it, and a later request creates
a fresh row, so `requestedAt` is the time of the current request. Self or
non-positive ISUs are 400, an unregistered participant 404.

Every mutation locks both user rows in ascending ISU order in one transaction
before reading the pair, which also serializes the very first request.
Concurrent same-direction requests stay one `PENDING` row; crossed requests
become one `ACCEPTED` row. The response profile is mapped inside the same
transaction.

## Schema

`V2__friendships.sql` creates `friendships` with requester and addressee foreign
keys, status and timestamp checks, a self-pair check and a unique expression
index on the unordered pair, then converts legacy `friend_requests`: two
reciprocal `ACTIVE` rows become one `ACCEPTED` row whose requester asked first,
a single `ACTIVE` row stays `PENDING`, `CANCELLED` rows are dropped.

## Notifications

Accepted transitions produce `REQUEST_RECEIVED` for the addressee of a new
request and `REQUEST_ACCEPTED` for the original requester; reject, cancel,
remove and idempotent retries produce nothing. These are [device
pushes](notifications.md), not new agent events. Authorised clients can
still read the friend list.

## Tests

`internal/feature/social`: `service_test.go` (transition matrix, retries, self
and unknown users, lock order, real concurrency on PostgreSQL) and
`http_test.go` (routes, anonymous denial); `internal/feature/users/http_test.go`
(lookup validation, removed legacy routes, `requestedAt` per state and after a
request is sent again).
