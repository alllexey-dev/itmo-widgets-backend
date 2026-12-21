# Coach booking pilot

This is an offline development check for [#734](https://github.com/alllexey-dev/ITMO.Widgets/issues/734).
It answers a narrower question than attendance: does a past day contain the
student's signed booking with this coach? It does not change reviews or
[ADR 0037](../../docs/decisions/0037-sport-teacher-reviews.md).

## Run from the Backend checkout

Use the Go version in `go.mod`, Rust with edition 2024 and a local checkout
of [tls-attest](https://github.com/alllexey-dev/tls-attest/tree/0226e4047da5d0d1b74b81abab369d9a2cadd8d8)
containing that commit. Go and Cargo dependencies must already be cached.
The script uses a temporary git archive, the upstream lock file and one
worker. Neither checkout needs generated bindings, credentials or a server.

```bash
bash tools/coachverifier/check.sh ../tls-attest
```

## One end-to-end attempt

The [Rust fixture](fixture.rs) starts a [Go test child](../internal/coachbooking/pipe_test.go)
for one operation. Only this test build uses the fixture certificate's
`example.com` origin on both sides. The ordinary policy instead includes
`host.go` and the ordinary verifier accepts only `my.itmo.ru`.

1. Go signs a synthetic login with a fresh test key and runs the normal
   access-token verifier and [booking policy](../internal/coachbooking/policy.go).
   Rust independently prepares the client's visible prefix from fixed
   synthetic metadata. The test HTTP/2 responder accepts a placeholder
   suffix of the expected length; it is not an ITMO.ID issuer.
2. The [verifier](verifier.rs) opens the client's proposal. Only the method,
   host, path, digest of the visible prefix and hidden length go to Go
   over [anonymous pipes](pipe.rs). No token, prefix or signature crosses
   that channel. A different owner, session or day fails at admission.
3. If admitted, the client talks to rustls and HTTP/2 entirely in memory.
   Only a completed `VerifierSession` can invoke the callback that hands
   the actual synthetic response bytes to Go. The test child never reads
   a calendar from a file. An incomplete exchange or HTTP 401 stops here.
4. Go rechecks the login and runs `Matches` over the received bytes. Only
   a true result releases the final verifier messages. The test changes the
   lesson id, booking status and coach in the responder. A different id
   can still match. A coach listed only in `other_lessons` cannot; the same
   coach as the actual teacher can. An empty day or a change of login
   after admission cannot confirm a booking.

The pipes exist only between test processes and are not an authentication
mechanism or an API. Do not expose the test helper to a client. No listener,
live Backend bridge, user data or real site is involved.

## Boundary for a future dev host

Keep the existing authenticated app request inside the trusted Backend
boundary. Do not send its bearer, signature, cookies or HTTP context to a
verifier. The phone must use the same access token for the selected personal
calendar request and hide its entire signature. If the access token changes,
restart the operation. Do not add a second token field.

1. Authenticate and check enrollment and the connected-client session filter.
   The caller comes from the signed access token and must match the request's
   principal, never an owner field or an unsigned claim from the proposal.
2. Admit only the exact `GET` of one past Moscow day on `my.itmo.ru`, with a
   single authorization header. Compare the visible prefix and hidden length
   to the authenticated credential. The local digest only compares bytes;
   it does not authenticate a token. The visible prefix can contain personal
   claims even without the signature.
3. Use a single live `VerifierSession` with the host's roots, time and an
   explicitly approved receipt. Do not use a client-supplied notary, receipt
   policy, signed file, calendar or verdict. Use only its completed outcome
   and recheck the owner before releasing the terminal messages. Abort on
   cancellation, any failure or 30 seconds, including while waiting for I/O.
4. The verifier sees the full answer. Do not log, persist or return the
   request, response, proof, identity, headers, token digest or message bytes.
   The application needs only the verdict. Drop both channels after the check.

No live receipt policy is configured. Before a dev endpoint can be considered,
the host must provide the one-shot trusted bridge and isolation, and the site
must meet [the library's conditions](https://github.com/alllexey-dev/tls-attest/blob/0226e4047da5d0d1b74b81abab369d9a2cadd8d8/src/handoff.rs).
Confirm separately that the endpoint requires exactly that identity, does
not echo credentials or serve another account's cached answer, and supports
the chosen receipt. The synthetic checks establish none of those site facts.
