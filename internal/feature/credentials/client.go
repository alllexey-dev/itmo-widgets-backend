package credentials

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/outbound"
)

// Production endpoints of MyItmoApi 2.5.1 (MyItmoConfiguration.DEFAULT, ItmoIdConfiguration).
const (
	DefaultMyItmoBaseURL = "https://my.itmo.ru"
	DefaultItmoIDIssuer  = "https://id.itmo.ru/auth/realms/itmo"
	itmoIDClientID       = "student-personal-cabinet"
	acceptLanguage       = "ru"
)

// Transport limits. MyItmoApi runs on OkHttp's defaults (10 s to connect, 10 s per read) without a call deadline;
// one hop here is bounded as a whole instead, generously, and a body over the limit is a malformed answer.
const (
	connectTimeout = 10 * time.Second
	hopTimeout     = 60 * time.Second
	maxBody        = 16 << 20
)

// NewHTTPClient is the outbound client of My ITMO and ITMO.ID: no redirects, no cookies, as MyItmoApi's engine.
func NewHTTPClient() *outbound.Client {
	return outbound.New(outbound.Options{
		ConnectTimeout: connectTimeout,
		Timeout:        hopTimeout,
		MaxBody:        maxBody,
		Redirects:      outbound.RedirectNever,
	})
}

// errKind is the MyItmoException subclass an error stands for.
type errKind int

const (
	kindNetwork errKind = iota // MyItmoException.Network: no answer
	kindHTTP                   // MyItmoException.Http: a status outside 2xx
	kindAuth                   // MyItmoException.Auth: 401 from My ITMO, an OAuth error, an ended session
	kindAPI                    // MyItmoException.Api: a nonzero error_code or code
	kindEmpty                  // MyItmoException.Empty: a 2xx answer without result
	kindDecode                 // MyItmoException.Decode: an answer of another shape
)

var kindNames = map[errKind]string{
	kindNetwork: "Network", kindHTTP: "Http", kindAuth: "Auth", kindAPI: "Api", kindEmpty: "Empty", kindDecode: "Decode",
}

// itmoError is a failure of My ITMO or ITMO.ID. It carries a status and a code, never a body, a message or a token.
type itmoError struct {
	kind   errKind
	status int
	code   int
	cause  error
}

func (e *itmoError) Error() string {
	text := "my itmo: " + kindNames[e.kind]
	if e.status != 0 {
		text += fmt.Sprintf(" (status %d)", e.status)
	}
	if e.kind == kindAPI {
		text += fmt.Sprintf(" (code %d)", e.code)
	}
	if e.cause != nil {
		text += ": " + e.cause.Error()
	}
	return text
}

func (e *itmoError) Unwrap() error { return e.cause }

func authError(status int) error { return &itmoError{kind: kindAuth, status: status} }

func decodeError(cause error) error { return &itmoError{kind: kindDecode, cause: cause} }

func isKind(err error, kind errKind) bool {
	var e *itmoError
	return errors.As(err, &e) && e.kind == kind
}

// sendError turns an outbound error into the library's view: a transport failure is Network; anything else (a
// request inside a transaction, an invalid request) is a bug and stays as it is.
func sendError(err error) error {
	var f *outbound.Failure
	if errors.As(err, &f) {
		if f.Kind == outbound.Network {
			return &itmoError{kind: kindNetwork, cause: f}
		}
		return decodeError(f)
	}
	return err
}

// itmoID is the one ITMO.ID call Backend makes: the refresh of the technical account's tokens (ItmoIdClient.refresh).
type itmoID struct {
	http     *outbound.Client
	endpoint *url.URL
	clock    clock.Clock
}

func newItmoID(http *outbound.Client, issuer string, c clock.Clock) (*itmoID, error) {
	endpoint, err := url.Parse(strings.TrimRight(issuer, "/") + "/protocol/openid-connect/token")
	if err != nil {
		return nil, errors.New("credentials: invalid ITMO.ID issuer")
	}
	return &itmoID{http: http, endpoint: endpoint, clock: c}, nil
}

// formEncode writes parameters in their order, as Ktor's FormDataContent does.
func formEncode(pairs ...string) []byte {
	var b strings.Builder
	for i := 0; i < len(pairs); i += 2 {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(url.QueryEscape(pairs[i]))
		b.WriteByte('=')
		b.WriteString(url.QueryEscape(pairs[i+1]))
	}
	return []byte(b.String())
}

// refresh trades refreshToken for a new token set, with no retry. An OAuth error is Auth; a server, transport or
// decode failure leaves the session decision to the caller.
func (c *itmoID) refresh(ctx context.Context, refreshToken string) (tokenSet, error) {
	if strings.TrimSpace(refreshToken) == "" {
		return tokenSet{}, decodeError(nil)
	}
	header := http.Header{}
	header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	header.Set("Accept", "application/json")
	resp, err := c.http.Send(ctx, outbound.Request{
		URL:    c.endpoint,
		Method: http.MethodPost,
		Header: header,
		Body: formEncode(
			"refresh_token", refreshToken,
			"scopes", "openid profile",
			"client_id", itmoIDClientID,
			"grant_type", "refresh_token",
		),
	})
	if err != nil {
		return tokenSet{}, sendError(err)
	}
	if resp.BodyState != outbound.BodyRead {
		return tokenSet{}, decodeError(nil)
	}
	status := resp.Status
	if status >= 500 && status <= 599 {
		return tokenSet{}, &itmoError{kind: kindHTTP, status: status}
	}
	var tree json.RawMessage
	isJSON := jsonx.Unmarshal(resp.Body, &tree) == nil
	if isJSON && len(tree) > 0 && tree[0] == '{' {
		var probe struct {
			Error json.RawMessage `json:"error"`
		}
		if jsonx.Unmarshal(tree, &probe) == nil && len(probe.Error) > 0 && probe.Error[0] == '"' {
			var text string
			if jsonx.Unmarshal(probe.Error, &text) == nil && strings.TrimSpace(text) != "" {
				return tokenSet{}, authError(status)
			}
		}
	}
	if status < 200 || status > 299 {
		return tokenSet{}, &itmoError{kind: kindHTTP, status: status}
	}
	if !isJSON {
		return tokenSet{}, decodeError(nil)
	}
	var w tokenWire
	if err := jsonx.Unmarshal(tree, &w); err != nil {
		return tokenSet{}, decodeError(nil)
	}
	if w.AccessToken == nil || w.ExpiresIn == nil || w.RefreshToken == nil || w.RefreshExpiresIn == nil || w.IDToken == nil {
		return tokenSet{}, decodeError(nil)
	}
	access, refresh, id := string(*w.AccessToken), string(*w.RefreshToken), string(*w.IDToken)
	if strings.TrimSpace(access) == "" || strings.TrimSpace(refresh) == "" || strings.TrimSpace(id) == "" ||
		*w.ExpiresIn < 0 || *w.RefreshExpiresIn < 0 {
		return tokenSet{}, decodeError(nil)
	}
	accessLifetime, ok1 := seconds(int64(*w.ExpiresIn))
	refreshLifetime, ok2 := seconds(int64(*w.RefreshExpiresIn))
	if !ok1 || !ok2 {
		return tokenSet{}, decodeError(nil)
	}
	issuedAt := c.clock.Now().UTC()
	return tokenSet{
		accessToken:      access,
		accessExpiresAt:  issuedAt.Add(accessLifetime),
		refreshToken:     refresh,
		refreshExpiresAt: issuedAt.Add(refreshLifetime),
		idToken:          id,
	}, nil
}

// seconds is n seconds, false when a Duration cannot hold it.
func seconds(n int64) (time.Duration, bool) {
	if n > int64(1<<63-1)/int64(time.Second) {
		return 0, false
	}
	return time.Duration(n) * time.Second, true
}

// myItmoAPI is the My ITMO transport of the technical account: the bearer token of tokens, one refresh and one retry
// on 401 (MyItmoAuth), and the `error_code`/`result` envelope (ItmoTransport).
type myItmoAPI struct {
	http   *outbound.Client
	base   *url.URL
	tokens *tokenManager
}

// get is the `result` member of GET path?query (an encoded query, "" for none), sent with access.
func (a *myItmoAPI) get(ctx context.Context, access, path, query string) (json.RawMessage, error) {
	target := a.base.JoinPath(path)
	target.RawQuery = query
	send := func(token string) (*outbound.Response, error) {
		header := http.Header{}
		header.Set("Accept", "application/json")
		header.Set("Accept-Language", acceptLanguage)
		header.Set("Authorization", "Bearer "+token)
		resp, err := a.http.Send(ctx, outbound.Request{URL: target, Method: http.MethodGet, Header: header})
		if err != nil {
			return nil, sendError(err)
		}
		return resp, nil
	}
	resp, err := send(access)
	if err != nil {
		return nil, err
	}
	if resp.Status == http.StatusUnauthorized {
		refreshed, err := a.tokens.refreshObserved(ctx, access)
		if err != nil {
			return nil, err
		}
		if resp, err = send(refreshed); err != nil {
			return nil, err
		}
		if resp.Status == http.StatusUnauthorized {
			return nil, authError(http.StatusUnauthorized)
		}
	}
	if resp.BodyState != outbound.BodyRead {
		return nil, decodeError(nil)
	}
	return envelopeResult(resp.Status, resp.Body)
}

// envelopeResult reads the standard envelope in ItmoTransport's order: a nonzero `error_code` (or, without one,
// `code`) first, then 401, then any other status, then the shape.
func envelopeResult(status int, body []byte) (json.RawMessage, error) {
	var tree json.RawMessage
	isJSON := jsonx.Unmarshal(body, &tree) == nil
	if isJSON && len(tree) > 0 && tree[0] == '{' {
		var probe struct {
			ErrorCode json.RawMessage `json:"error_code"`
			Code      json.RawMessage `json:"code"`
		}
		if jsonx.Unmarshal(tree, &probe) == nil {
			code := intOrNull(probe.ErrorCode)
			if code == nil {
				code = intOrNull(probe.Code)
			}
			if code != nil && *code != 0 {
				return nil, &itmoError{kind: kindAPI, status: status, code: *code}
			}
		}
	}
	if status == http.StatusUnauthorized {
		return nil, authError(status)
	}
	if status < 200 || status > 299 {
		return nil, &itmoError{kind: kindHTTP, status: status}
	}
	if !isJSON {
		return nil, decodeError(nil)
	}
	var envelope struct {
		ErrorCode    *kInt           `json:"error_code"`
		ErrorMessage *kString        `json:"error_message"`
		Result       json.RawMessage `json:"result"`
	}
	if err := jsonx.Unmarshal(tree, &envelope); err != nil {
		return nil, decodeError(err)
	}
	if envelope.ErrorCode != nil && *envelope.ErrorCode != 0 {
		return nil, &itmoError{kind: kindAPI, status: status, code: int(*envelope.ErrorCode)}
	}
	if envelope.Result == nil || string(envelope.Result) == "null" {
		return nil, &itmoError{kind: kindEmpty}
	}
	return envelope.Result, nil
}

func parseBase(raw string) (*url.URL, error) {
	base, err := url.Parse(raw)
	if err != nil || base.Scheme == "" || base.Host == "" {
		return nil, errors.New("credentials: invalid My ITMO base URL")
	}
	return base, nil
}
