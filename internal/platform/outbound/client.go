package outbound

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
)

// ErrInTransaction is returned, before any I/O, by a request made with a context that carries an active database
// transaction. It is a programming error: upstream calls happen outside transactions, so a slow service never holds
// a connection and its locks.
var ErrInTransaction = errors.New("outbound: no upstream I/O inside a database transaction")

// ErrManualRedirectMethod is a non-GET request on a client with RedirectManual, a programming error.
var ErrManualRedirectMethod = errors.New("outbound: manual redirects are followed for GET only")

// RedirectPolicy is how a Client treats 3xx responses. The zero value is RedirectNever.
type RedirectPolicy struct {
	kind redirectKind
	max  int
}

type redirectKind int

const (
	redirectNever redirectKind = iota
	redirectNormal
	redirectManual
)

// NormalRedirectLimit is the most requests of one RedirectNormal chain, the limit of a default http.Client: a
// redirect from the last of them is a TOO_MANY_REDIRECTS failure (on the target the caller asked for).
const NormalRedirectLimit = 10

var (
	// RedirectNever returns every 3xx response to the caller.
	RedirectNever = RedirectPolicy{kind: redirectNever}
	// RedirectNormal follows redirects inside net/http, except from https to http: that 3xx goes back to the
	// caller. A chain longer than NormalRedirectLimit requests is a TOO_MANY_REDIRECTS failure.
	RedirectNormal = RedirectPolicy{kind: redirectNormal}
)

// RedirectManual follows up to max redirects of a GET in the client itself: each hop is a new GET with the same
// headers and its own request timeout, the Location may be relative, and the response carries the URL of the last
// hop. A missing or unusable Location is BAD_REDIRECT, a longer chain TOO_MANY_REDIRECTS. max below 0 panics.
func RedirectManual(maxRedirects int) RedirectPolicy {
	if maxRedirects < 0 {
		panic("outbound: the redirect limit must not be negative")
	}
	return RedirectPolicy{kind: redirectManual, max: maxRedirects}
}

func (p RedirectPolicy) String() string {
	switch p.kind {
	case redirectNormal:
		return "Normal"
	case redirectManual:
		return fmt.Sprintf("Manual(%d)", p.max)
	}
	return "Never"
}

// Options is the fixed part of a Client.
type Options struct {
	// ConnectTimeout bounds opening a connection, the TLS handshake included. Must be positive.
	ConnectTimeout time.Duration
	// Timeout bounds one hop: sending the request, the response headers and reading the (bounded) body. Each manual
	// redirect gets its own. Must be positive.
	Timeout time.Duration
	// MaxBody is the longest body read, in bytes. Must be positive.
	MaxBody int64
	// Redirects is the redirect policy; the zero value is RedirectNever.
	Redirects RedirectPolicy
	// UserAgent is sent when a request has no User-Agent header of its own; "" leaves Go's default.
	UserAgent string
	// Proxy picks the proxy of a request (http.ProxyURL for a fixed one); nil connects directly. The proxy host is
	// resolved per connection.
	Proxy func(*http.Request) (*url.URL, error)
	// Jar keeps cookies between requests and redirect hops (ISU); nil keeps none.
	Jar http.CookieJar
	// Transport replaces the transport built from ConnectTimeout and Proxy (tests).
	Transport http.RoundTripper
}

// Client is an outbound HTTP client; safe for concurrent use.
type Client struct {
	http      *http.Client
	timeout   time.Duration
	maxBody   int64
	redirects RedirectPolicy
	userAgent string
}

// New is a client with opts. A non-positive timeout or body limit panics: a wiring bug, found at startup.
func New(opts Options) *Client {
	if opts.ConnectTimeout <= 0 {
		panic("outbound: the connect timeout must be positive")
	}
	if opts.Timeout <= 0 {
		panic("outbound: the request timeout must be positive")
	}
	if opts.MaxBody <= 0 {
		panic("outbound: the body limit must be positive")
	}
	transport := opts.Transport
	if transport == nil {
		dialer := &net.Dialer{Timeout: opts.ConnectTimeout, KeepAlive: 30 * time.Second}
		transport = &http.Transport{
			Proxy:                 opts.Proxy,
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   opts.ConnectTimeout,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          10,
			IdleConnTimeout:       90 * time.Second,
			ExpectContinueTimeout: time.Second,
		}
	}
	client := &http.Client{Transport: transport, Jar: opts.Jar}
	switch opts.Redirects.kind {
	case redirectNormal:
		client.CheckRedirect = normalRedirect
	default:
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	return &Client{http: client, timeout: opts.Timeout, maxBody: opts.MaxBody, redirects: opts.Redirects, userAgent: opts.UserAgent}
}

// errTooManyRedirects stops a RedirectNormal chain; exchange turns it into a TOO_MANY_REDIRECTS failure.
var errTooManyRedirects = errors.New("outbound: too many redirects")

func normalRedirect(next *http.Request, via []*http.Request) error {
	if len(via) >= NormalRedirectLimit {
		return errTooManyRedirects
	}
	if strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && strings.EqualFold(next.URL.Scheme, "http") {
		return http.ErrUseLastResponse
	}
	return nil
}

var redirectStatuses = map[int]bool{301: true, 302: true, 303: true, 307: true, 308: true}

// Send sends req and returns its final response with the body read (bounded) or not, as req.ReadBody decides. An
// HTTP status is no error. The errors are *Failure, ErrInTransaction, ErrManualRedirectMethod and an invalid
// request (a nil URL or a bad method); none of them carries a secret.
func (c *Client) Send(ctx context.Context, req Request) (*Response, error) {
	if db.Active(ctx) {
		return nil, ErrInTransaction
	}
	method := req.method()
	if req.URL == nil {
		return nil, errors.New("outbound: a request has a URL")
	}
	manual := c.redirects.kind == redirectManual
	if manual && method != http.MethodGet {
		return nil, ErrManualRedirectMethod
	}
	target := req.URL
	for redirects := 0; ; redirects++ {
		resp, err := c.exchange(ctx, req, method, target, manual)
		if err != nil {
			return nil, err
		}
		if resp.location == nil {
			return resp.Response, nil
		}
		if redirects == c.redirects.max {
			return nil, failure(TooManyRedirects, method, target)
		}
		next, ok := Resolve(target, *resp.location)
		if !ok {
			return nil, failure(BadRedirect, method, target)
		}
		target = next
	}
}

// hop is the outcome of one exchange: a final response, or the Location of a manual redirect.
type hop struct {
	*Response
	location *string
}

func (c *Client) exchange(ctx context.Context, req Request, method string, target *url.URL, manual bool) (hop, error) {
	hopCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	var body io.Reader = http.NoBody
	if req.Body != nil {
		body = bytes.NewReader(req.Body)
	}
	httpReq, err := http.NewRequestWithContext(hopCtx, method, target.String(), body)
	if err != nil {
		// The error of NewRequest may quote the URL: only the redacted target goes out.
		return hop{}, fmt.Errorf("outbound: invalid request %s %s", method, Target(target))
	}
	for name, values := range req.Header {
		httpReq.Header[name] = append([]string(nil), values...)
	}
	if c.userAgent != "" && httpReq.Header.Get("User-Agent") == "" {
		httpReq.Header.Set("User-Agent", c.userAgent)
	}

	resp, err := c.http.Do(httpReq)
	if errors.Is(err, errTooManyRedirects) {
		return hop{}, failure(TooManyRedirects, method, target)
	}
	if err != nil {
		return hop{}, networkFailure(ctx, err, method, target)
	}
	defer resp.Body.Close()

	if manual && redirectStatuses[resp.StatusCode] {
		location := ""
		if values := resp.Header.Values("Location"); len(values) > 0 {
			location = values[0]
		}
		return hop{location: &location}, nil
	}

	out := &Response{URL: resp.Request.URL, Status: resp.StatusCode, Header: resp.Header}
	if req.ReadBody != nil && !req.ReadBody(resp.StatusCode) {
		out.BodyState = BodyNotRead
		return hop{Response: out}, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBody+1))
	if err != nil {
		return hop{}, networkFailure(ctx, err, method, target)
	}
	if int64(len(data)) > c.maxBody {
		out.BodyState = BodyTooLarge
		return hop{Response: out}, nil
	}
	out.Body = data
	return hop{Response: out}, nil
}

// Resolve is location (trimmed of whitespace) resolved against base;
// false when it is no URL or not an http(s) one.
func Resolve(base *url.URL, location string) (*url.URL, bool) {
	location = strings.TrimSpace(location)
	if location == "" {
		return nil, false
	}
	ref, err := url.Parse(location)
	if err != nil {
		return nil, false
	}
	resolved := base.ResolveReference(ref)
	if scheme := strings.ToLower(resolved.Scheme); scheme != "http" && scheme != "https" || resolved.Host == "" {
		return nil, false
	}
	return resolved, true
}
