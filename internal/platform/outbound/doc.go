// Package outbound is the one HTTP client of Backend for calls to other services, a port of the Kotlin
// OutboundHttpClient, OutboundMessages and HttpRedaction (docs/go-rewrite/platform.md section 6).
//
// Rules:
//
//   - Each integration builds its own Client from Options: a connect timeout, a request timeout per hop, a limit on
//     every body it reads and a RedirectPolicy. Reviews sync uses RedirectNormal, Gemini RedirectNever (through its
//     proxy), ISU RedirectManual(10) with a cookie jar; all of them 10 s to connect and a 5 MiB body limit (Gemini
//     1 MiB).
//   - A body longer than the limit is BodyTooLarge and none of it is kept; a body the caller did not ask for
//     (Request.ReadBody returns false for the status) is BodyNotRead and is closed unread. An HTTP status is never an
//     error: the caller maps it.
//   - What produced no usable response is a *Failure with the Kotlin kinds and text: NETWORK (with the cause named
//     the way the JDK names it, for example HttpTimeoutException or ConnectException), TOO_MANY_REDIRECTS and
//     BAD_REDIRECT. The text is "<KIND> <METHOD> <redacted target> [<cause>]".
//   - No error, log line or text form of this package carries a secret: a URL is reduced to Target (query string,
//     user info and fragment dropped), headers to their names (HeaderNames), a body to its size. The error of the
//     standard library (which quotes the full URL) is never kept or wrapped.
//   - No upstream I/O inside a database transaction: Send refuses a context with an active transaction of
//     internal/platform/db with ErrInTransaction, a programming error, before any network I/O.
//
// Client.Doer adapts a Client to the Do(*http.Request) shape of the JWKS fetcher in internal/platform/auth.
package outbound
