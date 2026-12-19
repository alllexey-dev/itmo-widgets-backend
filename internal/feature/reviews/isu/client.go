package isu

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/outbound"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Client reads ISU flow pages. Only the roster includes names, for link matching.
type Client interface {
	// Login opens an APEX session with the identity cookie.
	Login(ctx context.Context, identity string) (*Session, error)
	// Members are the ISU numbers and names of the flow's members on day; empty when ISU reports no data.
	Members(ctx context.Context, s *Session, flowID int64, day jsonx.LocalDate) ([]ports.FlowMember, error)
	// Teachers are the ISU numbers of the teachers in the flow's schedule; empty is valid.
	Teachers(ctx context.Context, s *Session, flowID int64) ([]int, error)
}

// ErrInTransaction is a call of the client inside a database transaction: a programming error.
var ErrInTransaction = errors.New("isu: ISU I/O requires no transaction")

// Session is an APEX session. RotatedIdentity is the KEYCLOAK_IDENTITY Keycloak issued during the login when it differs
// from the one used. ISU may silently replace the session number; the client then updates it.
type Session struct {
	mu               sync.Mutex
	id               string
	RotatedIdentity  *string
	RotatedExpiresAt *time.Time
	http             *outbound.Client
}

// NewSession is a session that was not opened by the HTTP client (fakes in tests).
func NewSession(id string, rotated *string, expiresAt *time.Time) *Session {
	return &Session{id: id, RotatedIdentity: rotated, RotatedExpiresAt: expiresAt}
}

// ID is the current session number.
func (s *Session) ID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.id
}

func (s *Session) setID(id string) {
	s.mu.Lock()
	s.id = id
	s.mu.Unlock()
}

// String and the other text forms never show the session number or the cookie.
func (s *Session) String() string       { return "IsuSession(redacted)" }
func (s *Session) GoString() string     { return s.String() }
func (s *Session) LogValue() slog.Value { return slog.StringValue(s.String()) }

// Category is a bounded operational category, never an ISU message or page content.
type Category string

const (
	Expired     Category = "EXPIRED"
	SessionLost Category = "SESSION_LOST"
	Network     Category = "NETWORK"
	HTTP        Category = "HTTP"
	Mapping     Category = "MAPPING"
)

// Failure is a failed ISU request. Reason tells a MAPPING failure apart (no-report, bad-isu, no-session,
// too-many-pages, too-large, unreadable, redirects): a fixed word, never page content.
type Failure struct {
	Category Category
	Where    string
	Status   int // 0 when there is none
	Reason   string
}

func (f *Failure) Error() string { return "ISU request failed" }

// Summary is a short technical line such as `HTTP 503 members/93724` or `MAPPING members/93724 no-report`, safe for
// logs and last_error.
func (f *Failure) Summary() string {
	parts := []string{string(f.Category)}
	if f.Status != 0 {
		parts = append(parts, strconv.Itoa(f.Status))
	}
	if f.Where != "" {
		parts = append(parts, f.Where)
	}
	if f.Reason != "" {
		parts = append(parts, f.Reason)
	}
	return strings.Join(parts, " ")
}

// CredentialStatus is what the failure says about the cookie: only an expired identity is EXPIRED.
func (f *Failure) CredentialStatus() wire.ServiceCredentialStatus {
	if f.Category == Expired {
		return wire.ServiceCredentialStatusExpired
	}
	return wire.ServiceCredentialStatusFailed
}

const (
	app             = "2143"
	loginWhere      = "login"
	identityCookie  = "KEYCLOAK_IDENTITY"
	maxRedirects    = 10
	maxMemberPages  = 20
	maxBodyBytes    = 5 * 1024 * 1024
	memberDayLayout = "02.01.2006"
)

var (
	sessionPattern = regexp.MustCompile(`[?&]p=2143:[^:&]*:([0-9]+)`)
	personPattern  = regexp.MustCompile(`PID:([0-9]+)`)
	minRowPattern  = regexp.MustCompile(`[?&]pg_min_row=([0-9]+)`)
)

// HTTPClient is the Client over ISU's APEX pages, paced by the request delay.
type HTTPClient struct {
	cfg      config.ISU
	clock    clock.Clock
	base     *url.URL
	identity *url.URL
	apexPath string
	// transport replaces the network in tests; nil is the real one.
	transport http.RoundTripper

	paceMu sync.Mutex
	last   time.Time // monotonic: pacing measures elapsed time, not the calendar
}

// NewHTTPClient is the client for cfg. The URLs were validated with the configuration.
func NewHTTPClient(cfg config.ISU, c clock.Clock) (*HTTPClient, error) {
	base, err := url.Parse(cfg.BaseURL)
	if err != nil {
		return nil, errors.New("isu: the base URL is not a URL")
	}
	identity, err := url.Parse(cfg.IdentityURL)
	if err != nil {
		return nil, errors.New("isu: the identity URL is not a URL")
	}
	return &HTTPClient{
		cfg: cfg, clock: c, base: base, identity: identity,
		apexPath: strings.TrimRight(base.Path, "/") + "/pls/apex/",
	}, nil
}

// identityJar keeps the cookies of one session and remembers the Max-Age of the last identity cookie Keycloak set,
// which the standard jar does not tell.
type identityJar struct {
	*cookiejar.Jar
	mu     sync.Mutex
	maxAge int
}

func (j *identityJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	for _, c := range cookies {
		if c.Name == identityCookie {
			j.mu.Lock()
			j.maxAge = c.MaxAge
			j.mu.Unlock()
		}
	}
	j.Jar.SetCookies(u, cookies)
}

func (c *HTTPClient) Login(ctx context.Context, identity string) (*Session, error) {
	if db.Active(ctx) {
		return nil, ErrInTransaction
	}
	inner, _ := cookiejar.New(nil)
	jar := &identityJar{Jar: inner}
	jar.Jar.SetCookies(c.identity, []*http.Cookie{{
		Name: identityCookie, Value: identity, Path: c.identity.Path, Secure: c.identity.Scheme == "https",
	}})
	client := outbound.New(outbound.Options{
		ConnectTimeout: c.cfg.ConnectTimeout,
		Timeout:        c.cfg.RequestTimeout,
		MaxBody:        maxBodyBytes,
		Redirects:      outbound.RedirectManual(maxRedirects),
		Jar:            jar,
		Transport:      c.transport,
	})
	if err := c.pace(ctx); err != nil {
		return nil, err
	}
	resp, err := c.fetch(ctx, client, c.apexURL("f?p="+app+":1"), loginWhere)
	if err != nil {
		return nil, err
	}
	if c.isIdentity(resp.URL) {
		return nil, &Failure{Category: Expired, Where: loginWhere}
	}
	if resp.Status != http.StatusOK {
		return nil, &Failure{Category: HTTP, Where: loginWhere, Status: resp.Status}
	}
	doc, err := document(resp, loginWhere)
	if err != nil {
		return nil, err
	}
	if doc.loginForm() {
		return nil, &Failure{Category: Expired, Where: loginWhere}
	}
	sessionID, ok := sessionOf(resp.URL)
	if !ok {
		return nil, &Failure{Category: Mapping, Where: loginWhere, Reason: "no-session"}
	}
	session := &Session{id: sessionID, http: client}
	for _, cookie := range jar.Cookies(c.identity) {
		if cookie.Name == identityCookie && cookie.Value != "" && cookie.Value != identity {
			value := cookie.Value
			session.RotatedIdentity = &value
			jar.mu.Lock()
			maxAge := jar.maxAge
			jar.mu.Unlock()
			if maxAge > 0 {
				at := c.clock.Now().Add(time.Duration(maxAge) * time.Second)
				session.RotatedExpiresAt = &at
			}
		}
	}
	return session, nil
}

func (c *HTTPClient) Members(ctx context.Context, s *Session, flowID int64, day jsonx.LocalDate) ([]ports.FlowMember, error) {
	if db.Active(ctx) {
		return nil, ErrInTransaction
	}
	where := "members/" + strconv.FormatInt(flowID, 10)
	target := c.apexURL("f?p=" + app + ":GR:" + s.ID() + "::NO:RP:GR_TYPE,GR_DATE,ID_POTOK,ID_DISTP:potok," +
		day.In(time.UTC).Format(memberDayLayout) + "," + strconv.FormatInt(flowID, 10) + ",")
	members := []ports.FlowMember{}
	seen := map[int]bool{}
	minRow := 1
	for index := range maxMemberPages {
		doc, at, err := c.reportPage(ctx, s, target, where)
		if err != nil {
			return nil, err
		}
		report := doc.membersReport()
		if report == nil {
			if index == 0 && doc.noData() {
				return members, nil
			}
			return nil, &Failure{Category: Mapping, Where: where, Reason: "no-report"}
		}
		for _, cell := range memberCells(report) {
			isu, err := strconv.Atoi(text(cell))
			if err != nil || isu <= 0 || isu > 1<<31-1 {
				return nil, &Failure{Category: Mapping, Where: where, Reason: "bad-isu"}
			}
			if !seen[isu] {
				seen[isu] = true
				members = append(members, ports.FlowMember{ISU: isu, Name: memberName(cell)})
			}
		}
		next, row, ok := c.nextPage(doc, at, minRow)
		if !ok {
			return members, nil
		}
		minRow, target = row, next
	}
	return nil, &Failure{Category: Mapping, Where: where, Reason: "too-many-pages"}
}

// reportPage is a page of the members report. ISU now and then serves it with neither the report nor nodatafound (4
// of 59 requests in a week of November 2026), and the same flow reads fine later, so such a page is asked once more.
func (c *HTTPClient) reportPage(ctx context.Context, s *Session, target *url.URL, where string) (*page, *url.URL, error) {
	if err := c.pace(ctx); err != nil {
		return nil, nil, err
	}
	doc, at, err := c.page(ctx, s, target, where)
	if err != nil {
		return nil, nil, err
	}
	if doc.membersReport() != nil || doc.noData() {
		return doc, at, nil
	}
	if err := c.pace(ctx); err != nil {
		return nil, nil, err
	}
	return c.page(ctx, s, target, where)
}

func (c *HTTPClient) Teachers(ctx context.Context, s *Session, flowID int64) ([]int, error) {
	if db.Active(ctx) {
		return nil, ErrInTransaction
	}
	where := "teachers/" + strconv.FormatInt(flowID, 10)
	if err := c.pace(ctx); err != nil {
		return nil, err
	}
	doc, _, err := c.page(ctx, s, c.apexURL("f?p="+app+":15:"+s.ID()+
		"::NO::SCH,SCH_POTOK_ID,SCH_TYPE,SCH_WEEK,SCH_ID,SCH_FOUND:1,"+strconv.FormatInt(flowID, 10)+",5,2,,TRUE"), where)
	if err != nil {
		return nil, err
	}
	teachers := []int{}
	seen := map[int]bool{}
	for _, href := range doc.linksContaining("PID:") {
		for _, m := range personPattern.FindAllStringSubmatch(href, -1) {
			isu, err := strconv.Atoi(m[1])
			if err != nil || isu <= 0 || isu > 1<<31-1 {
				return nil, &Failure{Category: Mapping, Where: where, Reason: "bad-isu"}
			}
			if !seen[isu] {
				seen[isu] = true
				teachers = append(teachers, isu)
			}
		}
	}
	return teachers, nil
}

// nextPage is the pagination link of the members report with the smallest first row after minRow. APEX renders
// such links (pg_R_<region> with pg_min_row) for a report longer than a page.
func (c *HTTPClient) nextPage(doc *page, at *url.URL, minRow int) (*url.URL, int, bool) {
	var best *url.URL
	bestRow := 0
	for _, href := range doc.linksContaining("pg_min_row") {
		m := minRowPattern.FindStringSubmatch(href)
		if m == nil {
			continue
		}
		row, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		next, ok := outbound.Resolve(at, href)
		if !ok || !c.isApex(next) || row <= minRow {
			continue
		}
		if best == nil || row < bestRow {
			best, bestRow = next, row
		}
	}
	return best, bestRow, best != nil
}

// page is a page of a live session: a request that ends on the identity realm, on the Keycloak form, outside APEX
// or without a session number lost the session.
func (c *HTTPClient) page(ctx context.Context, s *Session, start *url.URL, where string) (*page, *url.URL, error) {
	if s.http == nil {
		return nil, nil, errors.New("isu: the session was not opened by this client")
	}
	resp, err := c.fetch(ctx, s.http, start, where)
	if err != nil {
		return nil, nil, err
	}
	if c.isIdentity(resp.URL) {
		return nil, nil, &Failure{Category: SessionLost, Where: where}
	}
	if resp.Status != http.StatusOK {
		return nil, nil, &Failure{Category: HTTP, Where: where, Status: resp.Status}
	}
	doc, err := document(resp, where)
	if err != nil {
		return nil, nil, err
	}
	if doc.loginForm() || !c.isApex(resp.URL) {
		return nil, nil, &Failure{Category: SessionLost, Where: where}
	}
	sessionID, ok := sessionOf(resp.URL)
	if !ok {
		return nil, nil, &Failure{Category: SessionLost, Where: where}
	}
	// With a live ISU cookie APEX silently replaces an unknown session number and serves the page.
	if sessionID != s.ID() {
		s.setID(sessionID)
	}
	return doc, resp.URL, nil
}

func (c *HTTPClient) fetch(ctx context.Context, client *outbound.Client, start *url.URL, where string) (*outbound.Response, error) {
	resp, err := client.Send(ctx, outbound.Request{
		URL:      start,
		Header:   http.Header{"User-Agent": {c.cfg.UserAgent}, "Accept": {"text/html"}},
		ReadBody: func(status int) bool { return status == http.StatusOK },
	})
	if err != nil {
		var f *outbound.Failure
		if errors.As(err, &f) {
			if f.Kind == outbound.Network {
				return nil, &Failure{Category: Network, Where: where}
			}
			return nil, &Failure{Category: Mapping, Where: where, Reason: "redirects"}
		}
		return nil, err
	}
	if resp.BodyState == outbound.BodyTooLarge {
		return nil, &Failure{Category: Mapping, Where: where, Reason: "too-large"}
	}
	return resp, nil
}

func document(resp *outbound.Response, where string) (*page, error) {
	doc, err := parsePage(resp.Body)
	if err != nil {
		return nil, &Failure{Category: Mapping, Where: where, Reason: "unreadable"}
	}
	return doc, nil
}

// pace keeps the request delay between two ISU requests of the process.
func (c *HTTPClient) pace(ctx context.Context) error {
	c.paceMu.Lock()
	defer c.paceMu.Unlock()
	if !c.last.IsZero() {
		if wait := time.Until(c.last.Add(c.cfg.RequestDelay)); wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return &Failure{Category: Network, Where: "pace"}
			}
		}
	}
	c.last = time.Now()
	return nil
}

// apexURL is an APEX page; query is the part after the APEX path, such as `f?p=2143:1`.
func (c *HTTPClient) apexURL(query string) *url.URL {
	u, err := url.Parse(c.base.Scheme + "://" + c.base.Host + c.apexPath + query)
	if err != nil {
		panic("isu: an APEX URL does not parse") // built from a validated base and fixed parts
	}
	return u
}

func (c *HTTPClient) isIdentity(u *url.URL) bool {
	return sameOrigin(u, c.identity) && strings.HasPrefix(u.Path, c.identity.Path)
}

func (c *HTTPClient) isApex(u *url.URL) bool {
	return sameOrigin(u, c.base) && strings.HasPrefix(u.Path, c.apexPath) && strings.Contains(u.RawQuery, "p="+app+":")
}

func sameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Hostname(), b.Hostname()) && port(a) == port(b)
}

func port(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

func sessionOf(u *url.URL) (string, bool) {
	m := sessionPattern.FindStringSubmatch(u.String())
	if m == nil {
		return "", false
	}
	return m[1], true
}
