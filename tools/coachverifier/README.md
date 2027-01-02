# Coach booking pilot

This is an offline development check for [#734](https://github.com/alllexey-dev/ITMO.Widgets/issues/734).
It answers a narrower question than attendance: does a past day contain the
student's signed booking with this coach? It does not change reviews or
[ADR 0037](../../docs/decisions/0037-sport-teacher-reviews.md).

## Run from the Backend checkout

Use the Go version in `go.mod`, Python 3, Rust with edition 2024 and a local checkout
of [tls-attest](https://github.com/alllexey-dev/tls-attest/tree/0226e4047da5d0d1b74b81abab369d9a2cadd8d8)
containing that commit. Go and Cargo dependencies must already be cached.
The script uses a temporary git archive, the upstream lock file and one
worker. Neither checkout needs generated bindings, credentials or a server.

```bash
bash tools/coachverifier/check.sh ../tls-attest
```

## Isolated policy check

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

These pipes exist only between test processes. They are not an authentication
mechanism or an API. Do not expose the test helper to a client.

## Development HTTP stream

The second check uses a loopback HTTP/2 server, the usual JWT authentication
and authorization middleware, the [Go module](../internal/coachbooking/stream.go)
and one [Rust worker](worker.rs) per request. A synthetic client sends the
library's messages. The test binary uses the example origin. A separate
ordinary worker must reject the same exchange. Neither the app credential
nor the Go request headers are forwarded to a worker.

The tests cover a booking, a different owner, session, day or coach, an
empty day, a failed upstream login, an interruption after the first reply,
a different receipt and rejection by the ordinary worker. The Go tests
also exercise authentication failures, concurrent probes and cancellation
while the peer leaves the request body open.

Only a separate development host can add `NewDevStream`. The zero value and
an unspecified receipt register no routes. The host must provide the
existing identity, session and clock services, a trusted, read-only
`coach-verifier` sibling executable and a site-approved receipt. The host
name in the request is a routing check, **not** an authorization boundary.
Nothing imports this module from `cmd/backend`. The regular Docker image
does not contain these tools.

### Wire format for the debug client

- One `POST /api/dev/coach-booking` with the app bearer and content type
  `application/vnd.itmo-widgets.coach-booking.v1`. No cookies, query string,
  compression, retries or redirects. The client and handler need a single
  full-duplex TLS HTTP/2 stream, not a buffered HTTP/1 proxy. See
  [Go](https://go.dev/src/net/http/responsecontroller.go) and
  [OkHttp](https://github.com/square/okhttp/blob/master/okhttp/src/commonJvmAndroid/kotlin/okhttp3/RequestBody.kt).
- Integers are big endian. Start the request with the 10 ASCII bytes of
  the past Moscow day (`YYYY-MM-DD`) and a positive 64-bit coach number.
  Then send one length-prefixed tls-attest message at a time: four bytes
  for the unsigned size and 1 to 65536 message bytes. Flush each message.
- For each message read one batch. Byte 0 ends the attempt without
  confirmation. Byte 1 means continue. Byte 2 is the final batch. For 1
  and 2, read an unsigned 16-bit count (at most 32) followed by that many
  length-prefixed messages. Pass them to the client session in order. A
  final batch is not sufficient by itself: require its accepted outcome.
  Any unexpected byte, partial result, timeout or error is not proof.
- The admission and completion callbacks stay on private pipes. Only the
  verifier can supply the checked response to the policy. Only after both
  checks and a clean worker exit can the handler send a final batch.
  One stream at a time per module, 30 seconds, at most 2 MiB each way.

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

No live receipt policy is configured. Before any live use, isolate the
host and worker, check the entire duplex path including the edge, and
confirm [the library's conditions](https://github.com/alllexey-dev/tls-attest/blob/0226e4047da5d0d1b74b81abab369d9a2cadd8d8/src/handoff.rs).
Confirm separately that the endpoint requires exactly that identity, does
not echo credentials or serve another account's cached answer, and supports
the chosen receipt. The synthetic checks establish none of those site facts.
