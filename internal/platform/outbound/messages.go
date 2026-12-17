package outbound

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
)

// Request is one outbound request. Header values and the body may be secret, so its text forms (String, GoString,
// LogValue) show the header names and the body size only.
type Request struct {
	URL    *url.URL
	Method string // "" is GET
	Header http.Header
	Body   []byte // nil sends no body

	// ReadBody decides by the status of the final response whether its body is read; nil reads every body. A body
	// not read is closed unread and the response carries BodyNotRead.
	ReadBody func(status int) bool
}

func (r Request) method() string {
	if r.Method == "" {
		return http.MethodGet
	}
	return r.Method
}

func (r Request) String() string {
	return "OutboundRequest(" + r.method() + " " + Target(r.URL) + ", headers=" + HeaderNames(r.Header) +
		", body=" + bodySize(r.Body) + ")"
}

// GoString keeps %#v as safe as %v.
func (r Request) GoString() string { return r.String() }

// LogValue keeps slog as safe as %v.
func (r Request) LogValue() slog.Value { return slog.StringValue(r.String()) }

// BodyState is what became of the body of a response.
type BodyState int

const (
	// BodyRead means Response.Body holds the whole body (possibly empty).
	BodyRead BodyState = iota
	// BodyNotRead means the caller did not ask for the body of this status; it was closed unread.
	BodyNotRead
	// BodyTooLarge means the body exceeded the limit of the client; nothing of it is kept.
	BodyTooLarge
)

func (s BodyState) String() string {
	switch s {
	case BodyRead:
		return "Bytes"
	case BodyNotRead:
		return "NotRead"
	case BodyTooLarge:
		return "TooLarge"
	}
	return "BodyState(?)"
}

// Response is a final response. URL is the URL that answered, after any redirect the client followed.
type Response struct {
	URL    *url.URL
	Status int
	Header http.Header
	Body   []byte // nil unless BodyState is BodyRead
	BodyState
}

func (r *Response) String() string {
	body := r.BodyState.String()
	if r.BodyState == BodyRead {
		body = "Bytes(" + strconv.Itoa(len(r.Body)) + ")"
	}
	return "OutboundResponse(" + strconv.Itoa(r.Status) + " " + Target(r.URL) + ", headers=" + HeaderNames(r.Header) +
		", body=" + body + ")"
}

// GoString keeps %#v as safe as %v.
func (r *Response) GoString() string { return r.String() }

// LogValue keeps slog as safe as %v.
func (r *Response) LogValue() slog.Value { return slog.StringValue(r.String()) }

// ErrorKind is the class of a Failure, the Kotlin OutboundHttpError.
type ErrorKind string

const (
	// Network is an I/O problem: no connection, a timeout, a reset, a TLS failure, a cancelled context.
	Network ErrorKind = "NETWORK"
	// TooManyRedirects is a redirect chain longer than the limit of the policy.
	TooManyRedirects ErrorKind = "TOO_MANY_REDIRECTS"
	// BadRedirect is a manual redirect without a usable Location.
	BadRedirect ErrorKind = "BAD_REDIRECT"
	// TooLarge is used only by Client.Doer, whose callers expect an error for a body over the limit; Send reports
	// it as BodyTooLarge instead. Kotlin has no such kind.
	TooLarge ErrorKind = "TOO_LARGE"
)

// The cause names of a Network failure, the last word of its text.
const (
	CauseTimeout        = "timeout"         // the request timeout of a hop ran out
	CauseConnectTimeout = "connect timeout" // the connect timeout ran out before a connection was open
	CauseConnect        = "connect"         // no connection: refused, unreachable, or the host did not resolve
	CauseTLS            = "tls"             // the TLS handshake or the certificate failed
	CauseInterrupted    = "canceled"        // the caller's context was cancelled or ran out
	CauseIO             = "io"              // any other I/O error: a reset, a broken response
)

// Failure is an outbound request that produced no usable response. Its text names the kind, the method, the
// redacted target and, for Network, the cause name. The cause itself is not attached, because the errors
// of net/http quote the full URL; Unwrap gives only context.Canceled or context.DeadlineExceeded when the context
// ended the request.
type Failure struct {
	Kind   ErrorKind
	Method string
	Target string // already redacted
	Cause  string // one of the Cause constants; "" for the redirect kinds

	ctxErr error
}

func (f *Failure) Error() string {
	text := string(f.Kind) + " " + f.Method + " " + f.Target
	if f.Cause != "" {
		text += " " + f.Cause
	}
	return text
}

// Unwrap is context.Canceled or context.DeadlineExceeded when a context ended the request, else nil.
func (f *Failure) Unwrap() error { return f.ctxErr }

// Timeout reports a request or connect timeout of the client (not the caller's own deadline).
func (f *Failure) Timeout() bool { return f.Cause == CauseTimeout || f.Cause == CauseConnectTimeout }

func failure(kind ErrorKind, method string, u *url.URL) *Failure {
	return &Failure{Kind: kind, Method: method, Target: Target(u)}
}

// networkFailure classifies err, the error of an exchange under hop (the per-hop timeout) inside caller.
func networkFailure(caller context.Context, err error, method string, u *url.URL) *Failure {
	f := failure(Network, method, u)
	f.Cause = causeOf(caller, err)
	switch {
	case caller.Err() != nil:
		f.ctxErr = caller.Err()
	case errors.Is(err, context.DeadlineExceeded):
		f.ctxErr = context.DeadlineExceeded
	}
	return f
}

func causeOf(caller context.Context, err error) string {
	if caller.Err() != nil {
		return CauseInterrupted
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		if op.Timeout() {
			return CauseConnectTimeout
		}
		return CauseConnect
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return CauseConnect
	}
	if isTLS(err) {
		return CauseTLS
	}
	var timeout interface{ Timeout() bool }
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
		return CauseTimeout
	}
	return CauseIO
}

func isTLS(err error) bool {
	var verification *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var alert tls.AlertError
	var authority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	return errors.As(err, &verification) || errors.As(err, &record) || errors.As(err, &alert) ||
		errors.As(err, &authority) || errors.As(err, &hostname) || errors.As(err, &invalid)
}
