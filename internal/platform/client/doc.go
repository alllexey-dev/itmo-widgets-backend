// Package client reads what a client says about itself in request headers: `X-Client` ([ClientHeader], with the
// agent's `User-Agent` fallback) and the app's older `X-App-Version` ([ClientVersion]). The parsers never fail a
// request: a header that does not follow its format is ignored (docs/go-rewrite/platform.md, "Request headers and
// filters").
//
// A header value is the bytes the client sent. The Kotlin code read it through a servlet container that decodes
// headers as ISO-8859-1, one char per byte, so lengths here are byte lengths and whitespace is trimmed by byte.
//
// The package imports nothing from internal/wire or a feature; the wire package aliases [AppPlatform] and
// [ClientKind] where a response carries them.
package client
