// Package client reads what a client says about itself in request headers: `X-Client` ([ClientHeader], with the
// agent's `User-Agent` fallback) and the app's older `X-App-Version` ([ClientVersion]). The parsers never fail a
// request: a header that does not follow its format is ignored (docs/go-rewrite/platform.md, "Request headers and
// filters").
//
// A header value is the bytes the client sent: the limits are byte lengths, and keys and values are trimmed of ASCII
// whitespace only.
//
// The package imports nothing from internal/wire or a feature; the wire package aliases [AppPlatform] and
// [ClientKind] where a response carries them.
package client
