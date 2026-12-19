# Deferred ITMO session delivery

A disabled-by-default pilot for one registered, self-hosted
`itmo-widgets-agent`. It changes neither [pairing](connections.md#pairing)
nor the set of grants. No events, polling loop, key storage, sign-in or
client implementation are enabled by this API. Wire changes follow the
[compatibility rule](compatibility.md).

## Access and rollout

- Leave `AGENT_DELIVERY_ENABLED=false` until every Backend node has V47
  support and both clients can retain their pairing and verify a delivery.
  The setting gates agent routes and publishing. The agent must also be
  enabled, live (claimed and not revoked), active in the registry, public
  and self-hosted. No recent heartbeat is needed: the phone can publish
  while the agent is offline.
- **Phone** means the enrolled owner's ITMO.ID bearer, not a connection
  token. **Agent** means that connection's own bearer, never a cookie.
  Neither the web, even with `user`, nor MCP nor another app has access.
  Authentication supplies the owner and, for an agent, the connection.
  Headers such as `X-Client` grant nothing. Query parameters are refused.
- Only a fresh protocol-2 ITMO claim can be registered. After confirming
  locally that it retained the pairing, the agent sends that challenge's
  id within two minutes. This is an explicit capability declaration, not
  proof of key possession. A legacy or ordinary v2 claim is insufficient.
  A new QR renewal cancels any pending offer on that connection. Approval
  must wait for the owner to end both sessions and resets registration.
  No key or pairing secret is sent to these routes.
- Before rollback, turn the switch off on **all** nodes. This stops new
  offers and agent access, not the owner's recovery, cancellation, exact
  logout or ordinary revocation. Cancel outstanding offers and reconcile
  unused sessions. Do not mix in a pre-V47 server while any such sessions
  or registered connections remain: it does not reserve the extra session
  or guard exact logout. Disconnect those connections before such a rollback.

## Routes

Success is HTTP 200 in the standard envelope, with `Cache-Control: no-store`.
GET takes no body. POST takes a single UTF-8 `application/json` object of at
most 24 KiB. Every listed key is required. No extra, duplicate or null keys.
UUIDs are nonzero in the usual hyphenated form; timestamps are UTC ISO
instants ending in `Z`, seconds required and at most six fractional digits.

Agent prefix: `/api/client/itmo-delivery`.

| Method and suffix | Body | Response data |
|---|---|---|
| POST `/register` | `{pairingId}` | `{}` |
| GET (no suffix) | - | `{receipt, offer}`; offer null unless pending |
| POST `/decision` | `{deliveryId, version, decision}`, decision `ACK` or `REJECT` | `{}` |

Phone prefix: `/api/users/me/connections/{id}/itmo-delivery`, where
`id` is the exact connection id from [devices](connections.md#devices).

| Method and suffix | Body | Response data |
|---|---|---|
| GET (no suffix) | - | `{pairingId, receipt, cleanup}`; cleanup is an unused `ItmoSession` or null |
| POST (no suffix) | `DeliveryOffer` | `DeliveryReceipt` |
| POST `/cancel` | `{deliveryId, version}` | `{}` |
| POST `/closed` | `{sid}` after ending this exact session | `{}` |

`DeliveryReceipt` is `{deliveryId, version, phase}`. Before the first offer
the id is null, version 0, phase `EMPTY`. Otherwise the id and positive
int64 version identify the latest offer. Phases: `PENDING`, `ACKED` or
`CANCELLED`. An outcome is **not** evidence that the session is still live.

`DeliveryOffer` has only these fields:

| Field | Meaning |
|---|---|
| `deliveryId` | Fresh UUID for this offer, unchanged on retry |
| `pairingId` | Registered challenge id matching the phone's locally retained pairing |
| `expectedVersion` | The current receipt's version before publishing |
| `expectedApprovedAt` | Exact approval instant from the phone's current `ConnectionInfo` |
| `itmo` | New `ItmoSession {sid, expiresAt}`; session id as in pairing, expiry in the next 91 days |
| `itmoGrants` | Explicitly approved `itmo:refresh:student-personal-cabinet` and optionally `itmo:sso`, only if allowed by the live registry; no Widgets scopes |
| `sealedBlob` | 48 to 16384 opaque bytes, canonical base64url without padding |

## Retry, cancellation and logout

1. Publish once. The server reserves the proposed session, increments the
   version and keeps the old login active. An identical pending retry returns
   the same receipt without extending the deadline. After an uncertain
   response, read the receipt instead of replacing an offer. The slot lasts
   at most seven days and never past the proposed session's expiry.
2. The agent may read repeatedly. It must verify the sealed contents and
   their binding to the account, connection, pairing, version, session and
   approved grants before sending `ACK`. If unusable, send `REJECT`. Only a
   matching ACK switches the active session, grants and approval atomically.
   A timeout is **not** a failed login: repeat GET or the identical ACK,
   never start another sign-in. Check the current connection via
   `GET /api/client/me` before using a staged login after recovery. An
   old terminal receipt must never override a later closure or QR renewal.
3. The phone can cancel the matching pending version. Rejection, cancellation,
   expiry and revocation discard ciphertext without activating the offer.
   Revocation via the existing routes never waits for a decision. A successful
   ACK also erases the blob. Cleanup holds the old session after ACK or the
   proposed one after cancellation, until logout or expiry. Both are subject
   to the [client session filter](connections.md#the-client_session-rule).
4. The phone ends the unused session and reports its exact sid to `/closed`.
   Confirming an old sid after a concurrent ACK clears only the cleanup session.
   A new offer waits for this cleanup. To narrow grants, first end the current
   login and report its sid. For a disconnected client's active session use
   the existing `itmo-ended` route. **Never fall back to `itmo-closed`** for
   registered clients: older servers ignore its body, newer ones return
   409 `update_required`. A mismatch requires rereading state, not guessing.
5. The receipt and version survive cleanup until the next publication or
   connection deletion. Account deletion erases the whole slot. No request or
   response body, session id, blob, credential or key belongs in logs.

Invalid fields or body: 400 `invalid_request` or `invalid_request_data`;
non-JSON POST: 415. The normal 401, 403, 404 and 429 policies apply.
A wrong generation, unregistered pairing, busy slot, disallowed grant,
reserved session or required logout returns 409 `business_rule_violation`.
Read the connection and receipt again. Never infer a decision from error text.
